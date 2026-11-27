package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/BarracudaMVP/Wallet/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
)

const (
	operationBatchLimit    = 32
	operationBatchWindow   = 2 * time.Millisecond
	operationBatchTimeout  = 5 * time.Second
	operationBatchAttempts = 3
)

type queuedOperation struct {
	ctx      context.Context
	op       wallet.WalletOperation
	response chan batchOutcome
}

type walletOperationQueue struct {
	operations []queuedOperation
}

type batchOutcome struct {
	snapshot *wallet.Wallet
	err      error
}

func (repo *PostgreSQLWalletRepository) ApplyOperation(ctx context.Context, op wallet.WalletOperation) (*wallet.Wallet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	response := make(chan batchOutcome, 1)
	repo.operationMu.Lock()
	if repo.operationsClosed {
		repo.operationMu.Unlock()
		return nil, errors.New("wallet repository is shutting down")
	}
	queue := repo.pending[op.WalletID]
	if queue == nil {
		queue = &walletOperationQueue{}
		repo.pending[op.WalletID] = queue
		repo.operationWorkers.Add(1)
		go repo.runWalletQueue(op.WalletID, queue)
	}
	queue.operations = append(queue.operations, queuedOperation{ctx: ctx, op: op, response: response})
	repo.operationMu.Unlock()

	select {
	case outcome := <-response:
		return outcome.snapshot, outcome.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WaitForOperations closes the queue to new operations and waits for queued writes to finish.
func (repo *PostgreSQLWalletRepository) WaitForOperations() {
	repo.operationMu.Lock()
	repo.operationsClosed = true
	repo.operationMu.Unlock()
	repo.operationWorkers.Wait()
}

func (repo *PostgreSQLWalletRepository) runWalletQueue(id uuid.UUID, queue *walletOperationQueue) {
	defer repo.operationWorkers.Done()
	repo.operationMu.Lock()
	for len(queue.operations) > 0 {
		if len(queue.operations) < operationBatchLimit && !repo.operationsClosed {
			repo.operationMu.Unlock()
			time.Sleep(operationBatchWindow)
			repo.operationMu.Lock()
		}
		count := min(len(queue.operations), operationBatchLimit)
		operations := queue.operations[:count]
		queue.operations = queue.operations[count:]
		repo.operationMu.Unlock()

		repo.applyOperationBatch(operations)
		clear(operations)
		repo.operationMu.Lock()
	}
	delete(repo.pending, id)
	repo.operationMu.Unlock()
}

func (repo *PostgreSQLWalletRepository) applyOperationBatch(operations []queuedOperation) {
	active := operations[:0]
	for _, pending := range operations {
		if err := pending.ctx.Err(); err != nil {
			pending.response <- batchOutcome{err: err}
			continue
		}
		active = append(active, pending)
	}
	if len(active) == 0 {
		return
	}

	// One caller disconnecting must not cancel the shared transaction for everyone.
	ctx, cancel := context.WithTimeout(context.Background(), operationBatchTimeout)
	defer cancel()
	var outcomes []batchOutcome
	var err error
attempts:
	for attempt := 1; attempt <= operationBatchAttempts; attempt++ {
		outcomes, err = repo.sendOperationBatch(ctx, active)
		var pgErr *pgconn.PgError
		if attempt == operationBatchAttempts || !errors.As(err, &pgErr) ||
			(pgErr.Code != "40001" && pgErr.Code != "40P01") {
			break
		}
		select {
		case <-time.After(time.Duration(attempt) * 10 * time.Millisecond):
		case <-ctx.Done():
			err = ctx.Err()
			break attempts
		}
	}
	if err != nil {
		outcome := batchOutcome{err: fmt.Errorf("apply operation batch: %w", err)}
		for _, pending := range active {
			pending.response <- outcome
		}
		return
	}

	for i, pending := range active {
		pending.response <- outcomes[i]
	}
}

func (repo *PostgreSQLWalletRepository) sendOperationBatch(ctx context.Context, operations []queuedOperation) ([]batchOutcome, error) {
	var batch pgx.Batch
	for _, pending := range operations {
		op := pending.op
		batch.Queue(applyOperationSQL, op.OperationID, op.WalletID, string(op.Type), op.AmountMinor.String())
	}

	results := repo.pool.SendBatch(ctx, &batch)
	outcomes := make([]batchOutcome, len(operations))
	var scanErr error
	for i := range outcomes {
		var status wallet.WalletOperationStatus
		var reason *wallet.WalletOperationRejectionReason
		var balance *decimal.Decimal
		var id, ownerID *uuid.UUID
		var currency *string
		var createdAt, updatedAt *time.Time
		scanErr = results.QueryRow().Scan(
			&status, &reason, &balance, &id, &ownerID, &currency, &createdAt, &updatedAt,
		)
		if scanErr != nil {
			break
		}

		var snapshot *wallet.Wallet
		if status == wallet.Succeeded && balance != nil && id != nil && ownerID != nil &&
			currency != nil && createdAt != nil && updatedAt != nil {
			snapshot = &wallet.Wallet{
				ID:           *id,
				OwnerID:      *ownerID,
				BalanceMinor: *balance,
				Currency:     *currency,
				CreatedAt:    *createdAt,
				UpdatedAt:    *updatedAt,
			}
		}
		outcomes[i].snapshot, outcomes[i].err = operationOutcome(status, reason, snapshot)
	}
	// Closing drains the remaining messages and confirms the implicit commit.
	if err := errors.Join(scanErr, results.Close()); err != nil {
		return nil, err
	}
	return outcomes, nil
}

func operationOutcome(status wallet.WalletOperationStatus, reason *wallet.WalletOperationRejectionReason, snapshot *wallet.Wallet) (*wallet.Wallet, error) {
	switch status {
	case wallet.Succeeded:
		if snapshot != nil {
			return snapshot, nil
		}
	case wallet.Rejected:
		if reason != nil {
			switch *reason {
			case wallet.InsufficientFunds:
				return nil, wallet.ErrInsufficientFunds
			case wallet.BalanceOverflow:
				return nil, wallet.ErrBalanceOverflow
			}
		}
	case "CONFLICT":
		return nil, wallet.ErrOperationConflict
	case "WALLET_NOT_FOUND":
		return nil, wallet.ErrWalletNotFound
	}
	return nil, errors.New("invalid stored operation outcome")
}
