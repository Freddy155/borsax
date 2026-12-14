package migrations

import _ "embed"

//go:embed 001_init.sql
var SQL string

//go:embed 002_screener.sql
var Next string

//go:embed 003_accounts.sql
var Accounts string

//go:embed 004_admin.sql
var Admin string

//go:embed 005_portfolio.sql
var Portfolio string
