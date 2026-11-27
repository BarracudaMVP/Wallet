BEGIN;

ALTER TABLE wallets
    ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

CREATE TABLE wallet_operations (
    operation_id UUID PRIMARY KEY,
    wallet_id UUID NOT NULL REFERENCES wallets(id),
    operation_type TEXT NOT NULL CHECK (operation_type IN ('DEPOSIT', 'WITHDRAW')),
    amount_minor NUMERIC(20, 0) NOT NULL
        CHECK (amount_minor > 0 AND amount_minor <> 'NaN'::numeric),
    status TEXT NOT NULL DEFAULT 'CREATED'
        CHECK (status IN ('CREATED', 'SUCCEEDED', 'REJECTED')),
    rejection_reason TEXT
        CHECK (rejection_reason IN ('INSUFFICIENT_FUNDS', 'BALANCE_OVERFLOW')),
    balance_after_minor NUMERIC(20, 0)
        CHECK (balance_after_minor >= 0 AND balance_after_minor <> 'NaN'::numeric),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((status = 'SUCCEEDED') = (balance_after_minor IS NOT NULL)),
    CHECK ((status = 'REJECTED') = (rejection_reason IS NOT NULL))
);

COMMIT;