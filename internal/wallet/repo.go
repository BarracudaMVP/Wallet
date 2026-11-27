package wallet

import (
	"context"
	"uuid"
)

type WalletRepository interface {
	GetByID(ctx context.Context, id uuid.UUID) (*Wallet, error)
	ApplyOperation(ctx context.Context, op WalletOperation) (*Wallet, error)
}
