SELECT result_status, result_reason, result_balance, result_wallet_id, result_owner_id,
       result_currency, result_created_at, result_updated_at
FROM apply_wallet_operation_snapshot($1, $2, $3, $4::text::numeric);
