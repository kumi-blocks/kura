package migrations

import "embed"

//go:embed holders/*.sql catalog/*.sql ledger/*.sql read/*.sql
var FS embed.FS
