package postgres

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/BarracudaMVP/Wallet/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

func TestApplyOperationConcurrentAndIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := testDatabase(t, ctx)
	repo := NewPostgreSQLWalletRepository(pool)
	t.Cleanup(repo.WaitForOperations)
	walletID := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO wallets (id, owner_id, currency, balance_minor)
		VALUES ($1, $2, 'RUB', 1000)
	`, walletID, uuid.New()); err != nil {
		t.Fatal(err)
	}

	op := wallet.WalletOperation{
		WalletID: walletID, Type: wallet.Withdraw, AmountMinor: decimal.NewFromInt(800),
	}
	first, second := op, op
	first.OperationID, second.OperationID = uuid.New(), uuid.New()
	results := concurrentOperations(ctx, repo, first, second)
	var rejected wallet.WalletOperation
	for _, result := range results {
		if errors.Is(result.err, wallet.ErrInsufficientFunds) {
			rejected = result.op
			continue
		}
		if result.err != nil || result.snapshot == nil || !result.snapshot.BalanceMinor.Equal(decimal.NewFromInt(200)) {
			t.Fatalf("withdrawal: wallet = %+v, err = %v, want balance 200 or insufficient funds", result.snapshot, result.err)
		}
	}
	if rejected.OperationID == uuid.Nil() || errors.Is(results[0].err, wallet.ErrInsufficientFunds) == errors.Is(results[1].err, wallet.ErrInsufficientFunds) {
		t.Fatalf("expected one rejection, got %v and %v", results[0].err, results[1].err)
	}
	assertWalletBalance(t, ctx, repo, walletID, 200)

	deposit := wallet.WalletOperation{
		OperationID: uuid.New(), WalletID: walletID, Type: wallet.Deposit, AmountMinor: decimal.NewFromInt(800),
	}
	for _, result := range concurrentOperations(ctx, repo, deposit, deposit) {
		if result.err != nil || result.snapshot == nil || !result.snapshot.BalanceMinor.Equal(decimal.NewFromInt(1000)) {
			t.Fatalf("deposit replay: wallet = %+v, err = %v, want balance 1000", result.snapshot, result.err)
		}
	}
	assertWalletBalance(t, ctx, repo, walletID, 1000)

	if _, err := repo.ApplyOperation(ctx, rejected); !errors.Is(err, wallet.ErrInsufficientFunds) {
		t.Fatalf("rejected replay: got %v, want insufficient funds even after deposit", err)
	}
	deposit.AmountMinor = decimal.NewFromInt(801)
	if _, err := repo.ApplyOperation(ctx, deposit); !errors.Is(err, wallet.ErrOperationConflict) {
		t.Fatalf("ID reuse with modified amount: got %v, want conflict", err)
	}
	assertWalletBalance(t, ctx, repo, walletID, 1000)

	unknown := deposit
	unknown.WalletID, unknown.OperationID = uuid.New(), uuid.New()
	if _, err := repo.ApplyOperation(ctx, unknown); !errors.Is(err, wallet.ErrWalletNotFound) {
		t.Fatalf("unknown wallet: got %v, want wallet not found", err)
	}

	if _, err := pool.Exec(ctx, `UPDATE wallets SET balance_minor = $2::text::numeric WHERE id = $1`,
		walletID, wallet.MaxMinorUnits); err != nil {
		t.Fatal(err)
	}
	overflow := deposit
	overflow.OperationID = uuid.New()
	overflow.AmountMinor = decimal.NewFromInt(1)
	if _, err := repo.ApplyOperation(ctx, overflow); !errors.Is(err, wallet.ErrBalanceOverflow) {
		t.Fatalf("deposit overflow: got %v, want balance overflow", err)
	}
	current, err := repo.GetByID(ctx, walletID)
	if err != nil {
		t.Fatal(err)
	}
	if current.BalanceMinor.String() != wallet.MaxMinorUnits {
		t.Fatalf("overflow changed balance to %s, want %s", current.BalanceMinor, wallet.MaxMinorUnits)
	}
}

func TestConcurrentDepositsReturnIndividualBalances(t *testing.T) {
	const operationCount = 16
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := testDatabase(t, ctx)
	repo := NewPostgreSQLWalletRepository(pool)
	t.Cleanup(repo.WaitForOperations)
	walletID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO wallets (id, owner_id, currency) VALUES ($1, $2, 'RUB')`,
		walletID, uuid.New()); err != nil {
		t.Fatal(err)
	}

	operations := make([]wallet.WalletOperation, operationCount)
	for index := range operations {
		operations[index] = wallet.WalletOperation{
			OperationID: uuid.New(),
			WalletID:    walletID,
			Type:        wallet.Deposit,
			AmountMinor: decimal.NewFromInt(1),
		}
	}
	balances := make(map[string]bool, operationCount)
	for _, result := range concurrentOperations(ctx, repo, operations...) {
		if result.err != nil || result.snapshot == nil {
			t.Fatalf("deposit %s: wallet = %+v, err = %v", result.op.OperationID, result.snapshot, result.err)
		}
		balances[result.snapshot.BalanceMinor.String()] = true
	}
	for balance := 1; balance <= operationCount; balance++ {
		if !balances[strconv.Itoa(balance)] {
			t.Fatalf("missing returned balance %d in %v", balance, balances)
		}
	}
	assertWalletBalance(t, ctx, repo, walletID, operationCount)
}

func TestOperationReplayReturnsOriginalWalletSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := testDatabase(t, ctx)
	repo := NewPostgreSQLWalletRepository(pool)
	t.Cleanup(repo.WaitForOperations)

	walletID, ownerID := uuid.New(), uuid.New()
	createdAt := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `INSERT INTO wallets (id, owner_id, currency, created_at)
		VALUES ($1, $2, 'RUB', $3)`, walletID, ownerID, createdAt); err != nil {
		t.Fatal(err)
	}

	first := wallet.WalletOperation{
		OperationID: uuid.New(), WalletID: walletID, Type: wallet.Deposit, AmountMinor: decimal.NewFromInt(1),
	}
	second := first
	second.OperationID = uuid.New()
	results, err := repo.sendOperationBatch(ctx, []queuedOperation{{op: first}, {op: second}})
	if err != nil {
		t.Fatal(err)
	}
	for i, result := range results {
		w := result.snapshot
		if result.err != nil || w == nil || w.ID != walletID || w.OwnerID != ownerID || w.Currency != "RUB" ||
			!w.CreatedAt.Equal(createdAt) || !w.UpdatedAt.After(createdAt) ||
			!w.BalanceMinor.Equal(decimal.NewFromInt(int64(i+1))) {
			t.Fatalf("batch operation %d: wallet = %+v, err = %v, want its full snapshot with balance %d",
				i+1, w, result.err, i+1)
		}
	}
	original := results[0].snapshot

	if _, err := pool.Exec(ctx, `UPDATE wallets
		SET owner_id = $2, currency = 'EUR', created_at = $3, updated_at = clock_timestamp()
		WHERE id = $1`, walletID, uuid.New(), createdAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	replay, err := repo.ApplyOperation(ctx, first)
	if err != nil || replay == nil || replay.ID != original.ID || replay.OwnerID != original.OwnerID ||
		replay.Currency != original.Currency || !replay.BalanceMinor.Equal(original.BalanceMinor) ||
		!replay.CreatedAt.Equal(original.CreatedAt) || !replay.UpdatedAt.Equal(original.UpdatedAt) {
		t.Fatalf("replay: wallet = %+v, err = %v, want original snapshot %+v", replay, err, original)
	}
	assertWalletBalance(t, ctx, repo, walletID, 2)
}

type operationResult struct {
	op       wallet.WalletOperation
	snapshot *wallet.Wallet
	err      error
}

func concurrentOperations(ctx context.Context, repo *PostgreSQLWalletRepository, operations ...wallet.WalletOperation) []operationResult {
	results := make(chan operationResult, len(operations))
	start := make(chan struct{})
	for _, op := range operations {
		go func() {
			<-start
			w, err := repo.ApplyOperation(ctx, op)
			results <- operationResult{op: op, snapshot: w, err: err}
		}()
	}
	close(start)
	completed := make([]operationResult, len(operations))
	for index := range completed {
		completed[index] = <-results
	}
	return completed
}

func assertWalletBalance(t *testing.T, ctx context.Context, repo *PostgreSQLWalletRepository, id uuid.UUID, balance int64) {
	t.Helper()
	w, err := repo.GetByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !w.BalanceMinor.Equal(decimal.NewFromInt(balance)) {
		t.Fatalf("wallet balance = %s, want %d", w.BalanceMinor, balance)
	}
}

func testDatabase(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid TEST_DATABASE_URL")
	}
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = admin.Close(ctx)
	})
	schema := "wallet_test_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("cleanup test schema: %v", err)
		}
	})

	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MinConns = 0
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for _, filename := range []string{
		"../../migrations/001_create_wallets.sql",
		"../../migrations/002_create_wallet_operations.sql",
		"../../migrations/004_apply_wallet_operation.sql",
		"../../migrations/005_wallet_operation_snapshot.sql",
	} {
		script, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(script)); err != nil {
			t.Fatalf("apply %s: %v", filename, err)
		}
	}
	return pool
}
