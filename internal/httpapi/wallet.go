package httpapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"time"
	"uuid"

	"github.com/BarracudaMVP/Wallet/internal/wallet"
	"github.com/shopspring/decimal"
)

const maxWalletRequestBytes = 4 * 1024

type operationRequest struct {
	WalletID      string                     `json:"walletId"`
	OperationType wallet.WalletOperationType `json:"operationType"`
	Amount        jsontext.Value             `json:"amount"`
}

type balanceResponse struct {
	WalletID string         `json:"walletId,omitempty"`
	Currency string         `json:"currency,omitempty"`
	Balance  jsontext.Value `json:"balance"`
}

type walletResponse struct {
	WalletID  string         `json:"walletId"`
	OwnerID   string         `json:"ownerId"`
	Balance   jsontext.Value `json:"balance"`
	Currency  string         `json:"currency"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type WalletHandler struct {
	service *wallet.WalletService
}

func NewWalletHandler(service *wallet.WalletService) *WalletHandler {
	return &WalletHandler{service: service}
}

func (h *WalletHandler) GetBalance(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("walletId"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{"invalid_wallet_id"})
		return
	}

	result, err := h.service.GetBalance(r.Context(), id)
	if err != nil {
		writeWalletError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, balanceResponse{
		WalletID: result.ID.String(),
		Currency: result.Currency,
		Balance:  jsontext.Value(result.BalanceMinor.String()),
	})
}

func (h *WalletHandler) ApplyOperation(w http.ResponseWriter, r *http.Request) {
	var request operationRequest
	body := http.MaxBytesReader(w, r.Body, maxWalletRequestBytes)
	if err := json.UnmarshalRead(body, &request, json.RejectUnknownMembers(true)); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{"request_too_large"})
			return
		}
		writeJSON(w, http.StatusBadRequest, errorResponse{"invalid_json"})
		return
	}

	walletID, err := uuid.Parse(request.WalletID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{"invalid_wallet_id"})
		return
	}
	if request.Amount.Kind() != jsontext.KindNumber {
		writeJSON(w, http.StatusBadRequest, errorResponse{"invalid_amount"})
		return
	}
	amount, err := decimal.NewFromString(string(request.Amount))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{"invalid_amount"})
		return
	}

	keys := r.Header.Values("Idempotency-Key")
	var operationID uuid.UUID
	switch len(keys) {
	case 0:
	case 1:
		operationID, err = uuid.Parse(keys[0])
		if err != nil || operationID == uuid.Nil() {
			writeJSON(w, http.StatusBadRequest, errorResponse{"invalid_idempotency_key"})
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, errorResponse{"invalid_idempotency_key"})
		return
	}

	result, err := h.service.ApplyOperation(r.Context(), wallet.WalletOperation{
		OperationID: operationID,
		WalletID:    walletID,
		Type:        request.OperationType,
		AmountMinor: amount,
	})
	if err != nil {
		writeWalletError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, walletResponse{
		WalletID:  result.ID.String(),
		OwnerID:   result.OwnerID.String(),
		Balance:   jsontext.Value(result.BalanceMinor.String()),
		Currency:  result.Currency,
		CreatedAt: result.CreatedAt,
		UpdatedAt: result.UpdatedAt,
	})
}

func writeWalletError(w http.ResponseWriter, r *http.Request, err error) {
	status, code := http.StatusInternalServerError, "internal_error"
	switch {
	case errors.Is(err, wallet.ErrInvalidAmount):
		status, code = http.StatusBadRequest, "invalid_amount"
	case errors.Is(err, wallet.ErrInvalidOperationType):
		status, code = http.StatusBadRequest, "invalid_operation_type"
	case errors.Is(err, wallet.ErrWalletNotFound):
		status, code = http.StatusNotFound, "wallet_not_found"
	case errors.Is(err, wallet.ErrInsufficientFunds):
		status, code = http.StatusConflict, "insufficient_funds"
	case errors.Is(err, wallet.ErrBalanceOverflow):
		status, code = http.StatusConflict, "balance_overflow"
	case errors.Is(err, wallet.ErrOperationConflict):
		status, code = http.StatusConflict, "operation_conflict"
	default:
		slog.ErrorContext(r.Context(), "wallet request failed", "error", err)
	}
	writeJSON(w, status, errorResponse{code})
}

func writeJSON(w http.ResponseWriter, status int, response any) {
	payload, err := json.Marshal(response)
	if err != nil {
		slog.Error("encode wallet response", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(payload); err != nil {
		slog.Debug("write wallet response", "error", err)
	}
}
