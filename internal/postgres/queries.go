package postgres

import _ "embed"

//go:embed sql/get_wallet.sql
var getWallet string

//go:embed sql/list_wallets.sql
var listWalletsSQL string

//go:embed sql/apply_operation.sql
var applyOperationSQL string
