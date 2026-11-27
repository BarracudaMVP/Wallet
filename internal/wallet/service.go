package wallet

import (
	"context"
	"uuid"
)

type WalletService struct {
	repo WalletRepository
}

func NewWalletService(repo WalletRepository) *WalletService {
	return &WalletService{repo: repo}
}

func (s *WalletService) GetBalance(ctx context.Context, id uuid.UUID) (*Wallet, error) {
	return s.repo.GetByID(ctx, id)
}

func (s *WalletService) ApplyOperation(ctx context.Context, op WalletOperation) (*Wallet, error) {
	if err := op.Validate(); err != nil {
		return nil, err
	}
	if op.OperationID == uuid.Nil() {
		op.OperationID = uuid.New()
	}
	return s.repo.ApplyOperation(ctx, op)
}
