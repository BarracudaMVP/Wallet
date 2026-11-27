package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/BarracudaMVP/Wallet/internal/wallet"
	"github.com/shopspring/decimal"
)

const (
	testWalletID    = "b8546aa8-445e-4449-83cb-13c7731aaef2"
	testOwnerID     = "4981fb0d-7848-44e7-a672-e82cb5d6c825"
	testOperationID = "bc16e134-943e-4015-8130-d0e9a7e646a1"
)

type walletRepositoryStub struct {
	get   func(uuid.UUID) (*wallet.Wallet, error)
	apply func(wallet.WalletOperation) (*wallet.Wallet, error)
}

func (stub walletRepositoryStub) GetByID(_ context.Context, id uuid.UUID) (*wallet.Wallet, error) {
	return stub.get(id)
}

func (stub walletRepositoryStub) ApplyOperation(_ context.Context, op wallet.WalletOperation) (*wallet.Wallet, error) {
	return stub.apply(op)
}

func TestApplyOperationReturnsWalletSnapshot(t *testing.T) {
	want := decimal.RequireFromString(wallet.MaxMinorUnits)
	h := NewWalletHandler(wallet.NewWalletService(walletRepositoryStub{
		apply: func(op wallet.WalletOperation) (*wallet.Wallet, error) {
			if op.WalletID.String() != testWalletID || op.OperationID.String() != testOperationID ||
				op.Type != wallet.Deposit || !op.AmountMinor.Equal(want) {
				t.Fatalf("unexpected operation: %+v", op)
			}
			return &wallet.Wallet{
				ID:           op.WalletID,
				OwnerID:      uuid.MustParse(testOwnerID),
				BalanceMinor: want,
				Currency:     "RUB",
				CreatedAt:    time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
				UpdatedAt:    time.Date(2026, 1, 1, 12, 10, 0, 0, time.UTC),
			}, nil
		},
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/wallet", strings.NewReader(operationBody(wallet.MaxMinorUnits)))
	req.Header.Set("Idempotency-Key", testOperationID)
	w := httptest.NewRecorder()
	h.ApplyOperation(w, req)
	checkResponse(t, w, http.StatusOK, `{"walletId":"b8546aa8-445e-4449-83cb-13c7731aaef2",`+
		`"ownerId":"4981fb0d-7848-44e7-a672-e82cb5d6c825","balance":99999999999999999999,`+
		`"currency":"RUB","createdAt":"2026-01-01T12:00:00Z","updatedAt":"2026-01-01T12:10:00Z"}`)
}

func TestApplyOperationValidatesRequest(t *testing.T) {
	valid := operationBody("100")
	tests := []struct {
		name   string
		body   string
		keys   []string
		status int
		code   string
	}{
		{"misspelled walletId", strings.Replace(valid, "walletId", "valletId", 1), nil, 400, "invalid_json"},
		{"wrong casing", strings.Replace(valid, "walletId", "WalletId", 1), nil, 400, "invalid_json"},
		{"duplicate member", strings.Replace(valid, `"amount":100`, `"amount":9,"amount":100`, 1), nil, 400, "invalid_json"},
		{"trailing JSON", valid + "{}", nil, 400, "invalid_json"},
		{"invalid UUID", strings.Replace(valid, testWalletID, "invalid", 1), nil, 400, "invalid_wallet_id"},
		{"quoted amount", operationBody(`"100"`), nil, 400, "invalid_amount"},
		{"fractional amount", operationBody("1.5"), nil, 400, "invalid_amount"},
		{"zero amount", operationBody("0"), nil, 400, "invalid_amount"},
		{"amount overflow", operationBody("100000000000000000000"), nil, 400, "invalid_amount"},
		{"exponent overflow", operationBody("1e2147483647"), nil, 400, "invalid_amount"},
		{"invalid type", strings.Replace(valid, "DEPOSIT", "deposit", 1), nil, 400, "invalid_operation_type"},
		{"empty key", valid, []string{""}, 400, "invalid_idempotency_key"},
		{"duplicate key", valid, []string{testOperationID, testOperationID}, 400, "invalid_idempotency_key"},
		{"zero key", valid, []string{uuid.Nil().String()}, 400, "invalid_idempotency_key"},
		{"oversized body", valid + strings.Repeat(" ", maxWalletRequestBytes), nil, 413, "request_too_large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := NewWalletHandler(wallet.NewWalletService(walletRepositoryStub{
				apply: func(wallet.WalletOperation) (*wallet.Wallet, error) {
					t.Fatal("invalid request reached the repository")
					return nil, nil
				},
			}))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/wallet", strings.NewReader(tc.body))
			for _, key := range tc.keys {
				req.Header.Add("Idempotency-Key", key)
			}
			w := httptest.NewRecorder()
			h.ApplyOperation(w, req)
			checkResponse(t, w, tc.status, fmt.Sprintf(`{"error":%q}`, tc.code))
		})
	}
}

func TestApplyOperationMapsRepositoryErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{wallet.ErrWalletNotFound, 404, "wallet_not_found"},
		{wallet.ErrInsufficientFunds, 409, "insufficient_funds"},
		{wallet.ErrBalanceOverflow, 409, "balance_overflow"},
		{wallet.ErrOperationConflict, 409, "operation_conflict"},
		{errors.New("database error"), 500, "internal_error"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h := NewWalletHandler(wallet.NewWalletService(walletRepositoryStub{
				apply: func(op wallet.WalletOperation) (*wallet.Wallet, error) {
					if op.OperationID == uuid.Nil() {
						t.Fatal("service did not generate an operation ID")
					}
					return nil, fmt.Errorf("repository: %w", tc.err)
				},
			}))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/wallet", strings.NewReader(operationBody("100")))
			w := httptest.NewRecorder()
			h.ApplyOperation(w, req)
			checkResponse(t, w, tc.status, fmt.Sprintf(`{"error":%q}`, tc.code))
		})
	}
}

func TestGetBalance(t *testing.T) {
	h := NewWalletHandler(wallet.NewWalletService(walletRepositoryStub{
		get: func(id uuid.UUID) (*wallet.Wallet, error) {
			if id.String() != testWalletID {
				t.Fatalf("unexpected wallet ID: %s", id)
			}
			return &wallet.Wallet{ID: id, Currency: "RUB", BalanceMinor: decimal.NewFromInt(123)}, nil
		},
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/wallets/"+testWalletID, nil)
	req.SetPathValue("walletId", testWalletID)
	w := httptest.NewRecorder()
	h.GetBalance(w, req)
	checkResponse(t, w, http.StatusOK, `{"walletId":"b8546aa8-445e-4449-83cb-13c7731aaef2","currency":"RUB","balance":123}`)
}

func operationBody(amount string) string {
	return fmt.Sprintf(`{"walletId":%q,"operationType":"DEPOSIT","amount":%s}`, testWalletID, amount)
}

func checkResponse(t *testing.T, w *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if w.Code != status || w.Body.String() != body {
		t.Fatalf("got status %d with body %s, want status %d with body %s", w.Code, w.Body.String(), status, body)
	}
	if w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected content type %q", w.Header().Get("Content-Type"))
	}
}
