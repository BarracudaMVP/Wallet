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
LANGUAGE plpgsql
VOLATILE
AS $$
DECLARE
    saved_operation wallet_operations%ROWTYPE;
    current_balance NUMERIC;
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
            result_balance := saved_operation.balance_after_minor;
        END IF;

        RETURN NEXT;
        RETURN;
    END IF;

    SELECT w.balance_minor
    INTO STRICT current_balance
    FROM wallets AS w
    WHERE w.id = p_wallet_id
    FOR NO KEY UPDATE;

    IF p_operation_type = 'WITHDRAW' THEN
        next_balance := current_balance - p_amount_minor;
    ELSE
        next_balance := current_balance + p_amount_minor;
    END IF;

    IF next_balance < 0 THEN
        result_status := 'REJECTED';
        result_reason := 'INSUFFICIENT_FUNDS';
    ELSIF next_balance > 99999999999999999999 THEN
        result_status := 'REJECTED';
        result_reason := 'BALANCE_OVERFLOW';
    ELSE
        result_status := 'SUCCEEDED';
        result_balance := next_balance;
    END IF;

    finished_at := clock_timestamp();
    UPDATE wallets AS w
    SET balance_minor = COALESCE(result_balance, current_balance),
        updated_at = finished_at
    WHERE w.id = p_wallet_id;

    UPDATE wallet_operations AS op
    SET status = result_status,
        rejection_reason = result_reason,
        balance_after_minor = result_balance,
        updated_at = finished_at
    WHERE op.operation_id = p_operation_id;

    RETURN NEXT;
END;
$$;
