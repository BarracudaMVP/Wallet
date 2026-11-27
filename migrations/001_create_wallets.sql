CREATE TABLE wallets (
    id UUID PRIMARY KEY,
    owner_id UUID NOT NULL,
    currency TEXT NOT NULL,
    balance_minor NUMERIC(20,0) NOT NULL DEFAULT 0
        CHECK (balance_minor >= 0 AND balance_minor <> 'NaN'::numeric)
);