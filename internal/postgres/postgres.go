package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sync"
	"uuid"

	"github.com/BarracudaMVP/Wallet/internal/config"
	"github.com/BarracudaMVP/Wallet/internal/wallet"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgreSQLWalletRepository struct {
	pool *pgxpool.Pool

	operationMu      sync.Mutex
	pending          map[uuid.UUID]*walletOperationQueue
	operationWorkers sync.WaitGroup
	operationsClosed bool
}

func NewPostgreSQLWalletRepository(pool *pgxpool.Pool) *PostgreSQLWalletRepository {
	return &PostgreSQLWalletRepository{
		pool:    pool,
		pending: make(map[uuid.UUID]*walletOperationQueue),
	}
}

func NewPool(ctx context.Context, cfg config.PostgresConfig) (*pgxpool.Pool, error) {
	if cfg.MaxConns > math.MaxInt32 {
		return nil, errors.New("POSTGRES_MAX_CONNS is too large")
	}
	poolCfg, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection settings")
	}

	poolCfg.MaxConns = int32(cfg.MaxConns)
	poolCfg.MinConns = int32(cfg.MinConns)
	poolCfg.MaxConnLifetime = cfg.MaxConnLifetime
	poolCfg.ConnConfig.ConnectTimeout = cfg.ConnectTimeout
	poolCfg.ConnConfig.RuntimeParams["default_transaction_isolation"] = "read committed"

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping PostgreSQL: %w", err)
	}
	return pool, nil

}

func (repo *PostgreSQLWalletRepository) GetAll(ctx context.Context) ([]*wallet.Wallet, error) {
	wallets := []*wallet.Wallet{}
	rows, err := repo.pool.Query(ctx, listWalletsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		w := &wallet.Wallet{}
		err = rows.Scan(&w.ID, &w.OwnerID, &w.Currency, &w.BalanceMinor, &w.CreatedAt, &w.UpdatedAt)
		if err != nil {
			return nil, err
		}
		wallets = append(wallets, w)
	}
	return wallets, rows.Err()
}

func (repo *PostgreSQLWalletRepository) GetByID(ctx context.Context, id uuid.UUID) (*wallet.Wallet, error) {
	w := &wallet.Wallet{}
	err := repo.pool.
		QueryRow(ctx, getWallet, id).
		Scan(&w.ID, &w.OwnerID, &w.Currency, &w.BalanceMinor, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, wallet.ErrWalletNotFound
	}
	if err != nil {
		return nil, err
	}
	return w, nil
}
