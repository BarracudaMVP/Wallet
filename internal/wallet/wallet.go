package wallet

import (
	"errors"
	"time"
	"uuid"

	"github.com/shopspring/decimal"
)

var maxOperationAmount = decimal.RequireFromString(MaxMinorUnits)
var (
	ErrInvalidAmount        = errors.New("invalid amount")
	ErrInvalidOperationType = errors.New("invalid operation type")
	ErrWalletNotFound       = errors.New("wallet not found")
	ErrInsufficientFunds    = errors.New("insufficient funds")
	ErrBalanceOverflow      = errors.New("balance overflow")
	ErrOperationConflict    = errors.New("operation ID reused with different parameters")
)

type Wallet struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	BalanceMinor decimal.Decimal
	Currency     string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}
type WalletOperation struct {
	OperationID       uuid.UUID
	WalletID          uuid.UUID
	Type              WalletOperationType
	AmountMinor       decimal.Decimal
	Status            WalletOperationStatus
	RejectionReason   *WalletOperationRejectionReason
	BalanceAfterMinor *decimal.Decimal
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

type WalletOperationType string

type WalletOperationStatus string

type WalletOperationRejectionReason string

const (
	MaxMinorUnits = "99999999999999999999"

	Deposit           WalletOperationType            = "DEPOSIT"
	Withdraw          WalletOperationType            = "WITHDRAW"
	Created           WalletOperationStatus          = "CREATED"
	Succeeded         WalletOperationStatus          = "SUCCEEDED"
	Rejected          WalletOperationStatus          = "REJECTED"
	InsufficientFunds WalletOperationRejectionReason = "INSUFFICIENT_FUNDS"
	BalanceOverflow   WalletOperationRejectionReason = "BALANCE_OVERFLOW"
)

func (op WalletOperation) Validate() error {
	if !op.AmountMinor.IsPositive() {
		return ErrInvalidAmount
	}
	if !op.AmountMinor.IsInteger() {
		return ErrInvalidAmount
	}
	if op.AmountMinor.GreaterThan(maxOperationAmount) {
		return ErrInvalidAmount
	}
	switch op.Type {
	case Deposit, Withdraw:
		return nil
	default:
		return ErrInvalidOperationType
	}
}
