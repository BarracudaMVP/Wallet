BEGIN;

ALTER TABLE wallet_operations
    ADD COLUMN owner_id_after UUID,
    ADD COLUMN currency_after TEXT,
    ADD COLUMN wallet_created_at TIMESTAMPTZ;

UPDATE wallet_operations AS op
SET owner_id_after = w.owner_id,
    currency_after = w.currency,
    wallet_created_at = w.created_at
FROM wallets AS w
WHERE w.id = op.wallet_id AND op.status = 'SUCCEEDED';

ALTER TABLE wallet_operations
    ADD CONSTRAINT wallet_operations_success_snapshot CHECK (
        (status = 'SUCCEEDED') = (owner_id_after IS NOT NULL)
        AND (status = 'SUCCEEDED') = (currency_after IS NOT NULL)
        AND (status = 'SUCCEEDED') = (wallet_created_at IS NOT NULL)
    );

CREATE FUNCTION apply_wallet_operation_snapshot(
    p_operation_id UUID,
    p_wallet_id UUID,
    p_operation_type TEXT,
    p_amount_minor NUMERIC
)
RETURNS TABLE (
    result_status TEXT,
    result_reason TEXT,
    result_balance NUMERIC,
    result_wallet_id UUID,
    result_owner_id UUID,
    result_currency TEXT,
    result_created_at TIMESTAMPTZ,
    result_updated_at TIMESTAMPTZ
)
LANGUAGE plpgsql
VOLATILE
AS $$
DECLARE
    saved_operation wallet_operations%ROWTYPE;
    current_wallet wallets%ROWTYPE;
    next_balance NUMERIC;
    finished_at TIMESTAMPTZ;
BEGIN
    INSERT INTO wallet_operations (operation_id, wallet_id, operation_type, amount_minor)
    SELECT p_operation_id, w.id, p_operation_type, p_amount_minor
    FROM wallets AS w
    WHERE w.id = p_wallet_id
    FOR KEY SHARE OF w
    ON CONFLICT (operation_id) DO NOTHING;

    IF NOT FOUND THEN
        SELECT op.*
        INTO saved_operation
        FROM wallet_operations AS op
        WHERE op.operation_id = p_operation_id;

        IF NOT FOUND THEN
            result_status := 'WALLET_NOT_FOUND';
        ELSIF saved_operation.wallet_id IS DISTINCT FROM p_wallet_id
            OR saved_operation.operation_type IS DISTINCT FROM p_operation_type
            OR saved_operation.amount_minor IS DISTINCT FROM p_amount_minor
        THEN
            result_status := 'CONFLICT';
        ELSE
            result_status := saved_operation.status;
            result_reason := saved_operation.rejection_reason;
            IF result_status = 'SUCCEEDED' THEN
                result_balance := saved_operation.balance_after_minor;
                result_wallet_id := saved_operation.wallet_id;
                result_owner_id := saved_operation.owner_id_after;
                result_currency := saved_operation.currency_after;
                result_created_at := saved_operation.wallet_created_at;
                result_updated_at := saved_operation.updated_at;
            END IF;
        END IF;

        RETURN NEXT;
        RETURN;
    END IF;

    SELECT w.*
    INTO STRICT current_wallet
    FROM wallets AS w
    WHERE w.id = p_wallet_id
    FOR NO KEY UPDATE;

    IF p_operation_type = 'WITHDRAW' THEN
        next_balance := current_wallet.balance_minor - p_amount_minor;
    ELSE
        next_balance := current_wallet.balance_minor + p_amount_minor;
    END IF;

    finished_at := clock_timestamp();
    IF next_balance < 0 THEN
        result_status := 'REJECTED';
        result_reason := 'INSUFFICIENT_FUNDS';
    ELSIF next_balance > 99999999999999999999 THEN
        result_status := 'REJECTED';
        result_reason := 'BALANCE_OVERFLOW';
    ELSE
        result_status := 'SUCCEEDED';
        result_balance := next_balance;
        result_wallet_id := current_wallet.id;
        result_owner_id := current_wallet.owner_id;
        result_currency := current_wallet.currency;
        result_created_at := current_wallet.created_at;
        result_updated_at := finished_at;
    END IF;

    UPDATE wallets AS w
    SET balance_minor = COALESCE(result_balance, current_wallet.balance_minor),
        updated_at = finished_at
    WHERE w.id = p_wallet_id;

    UPDATE wallet_operations AS op
    SET status = result_status,
        rejection_reason = result_reason,
        balance_after_minor = result_balance,
        owner_id_after = result_owner_id,
        currency_after = result_currency,
        wallet_created_at = result_created_at,
        updated_at = finished_at
    WHERE op.operation_id = p_operation_id;

    RETURN NEXT;
END;
$$;

CREATE OR REPLACE FUNCTION apply_wallet_operation(
    p_operation_id UUID,
    p_wallet_id UUID,
    p_operation_type TEXT,
    p_amount_minor NUMERIC
)
RETURNS TABLE (
    result_status TEXT,
    result_reason TEXT,
    result_balance NUMERIC
)
LANGUAGE sql
VOLATILE
AS $$
    SELECT snapshot.result_status, snapshot.result_reason, snapshot.result_balance
    FROM apply_wallet_operation_snapshot($1, $2, $3, $4) AS snapshot;
$$;

COMMIT;
