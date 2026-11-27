SELECT
id, owner_id, currency, balance_minor, created_at, updated_at
FROM wallets
WHERE id = $1