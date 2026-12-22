package httpkit

import (
	"slices"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	scopesKey = "x-kumi-scopes"
	module    = "kura"

	MarkMoney        = "money"
	MarkStepUp       = "step_up"
	MarkPlatformOnly = "platform_only"
	MarkSeparated    = "separated"
)

// PageLabel names the console page a scope serves, in both languages of the profile editor (ADR 32, 2.1).
type PageLabel struct {
	EN string `json:"en"`
	PT string `json:"pt"`
}

// ScopeDeclaration is one scope the product enforces, as Kagi builds its catalog from it (ADR 32, 2.2).
type ScopeDeclaration struct {
	Name        auth.Permission `json:"name"`
	Description string          `json:"description"`
	Label       PageLabel       `json:"label"`
	Marks       []string        `json:"marks,omitempty"`
}

// ScopeBlock is the x-kumi-scopes extension at the root of the contract.
type ScopeBlock struct {
	Module string             `json:"module"`
	Scopes []ScopeDeclaration `json:"scopes"`
}

var (
	pageLedgers      = PageLabel{EN: "Ledgers", PT: "Ledgers"}
	pageAssets       = PageLabel{EN: "Assets", PT: "Ativos"}
	pageAccounts     = PageLabel{EN: "Accounts", PT: "Contas"}
	pageHolders      = PageLabel{EN: "Holders", PT: "Titulares"}
	pageBalances     = PageLabel{EN: "Balances", PT: "Saldos"}
	pageStatements   = PageLabel{EN: "Statements", PT: "Extratos"}
	pageTransactions = PageLabel{EN: "Transactions", PT: "Transações"}
	pageHolds        = PageLabel{EN: "Holds", PT: "Bloqueios"}
	pageRoutes       = PageLabel{EN: "Routes", PT: "Rotas"}
	pageFees         = PageLabel{EN: "Fees", PT: "Tarifas"}
	pageLicense      = PageLabel{EN: "License", PT: "Licença"}
)

var declaredScopes = ScopeBlock{Module: module, Scopes: []ScopeDeclaration{
	{Name: ScopeLedgersRead, Description: "Read ledgers", Label: pageLedgers},
	{Name: ScopeLedgersWrite, Description: "Create ledgers", Label: pageLedgers},
	{Name: ScopeAssetsRead, Description: "Read assets", Label: pageAssets},
	{Name: ScopeAssetsWrite, Description: "Create assets", Label: pageAssets},
	{Name: ScopeAccountsRead, Description: "Read accounts, including the accounts of a holder", Label: pageAccounts},
	{Name: ScopeAccountsWrite, Description: "Create and update accounts", Label: pageAccounts},
	{Name: ScopeHoldersRead, Description: "Read holders", Label: pageHolders},
	{Name: ScopeHoldersWrite, Description: "Create and update holders", Label: pageHolders},
	{Name: ScopeBalancesRead, Description: "Read balances", Label: pageBalances},
	{Name: ScopeLimitsWrite, Description: "Set the overdraft limit of a balance", Label: pageBalances, Marks: []string{MarkStepUp}},
	{Name: ScopeStatementsRead, Description: "Read account statements and the daily closes of a ledger", Label: pageStatements},
	{Name: ScopeTransactionsRead, Description: "Read transactions and scheduled transactions", Label: pageTransactions},
	{Name: ScopeTransactionsWrite, Description: "Post transactions and schedule or cancel scheduled transactions", Label: pageTransactions, Marks: []string{MarkMoney}},
	{Name: ScopeTransactionsReverse, Description: "Reverse posted transactions", Label: pageTransactions, Marks: []string{MarkMoney}},
	{Name: ScopeHoldsRead, Description: "Read holds", Label: pageHolds},
	{Name: ScopeHoldsWrite, Description: "Create, commit and cancel holds", Label: pageHolds, Marks: []string{MarkMoney}},
	{Name: ScopeRoutesRead, Description: "Read routes and their versions", Label: pageRoutes},
	{Name: ScopeRoutesWrite, Description: "Create, update and delete routes", Label: pageRoutes},
	{Name: ScopeFeesRead, Description: "Read fee packages and simulate the fees of a posting", Label: pageFees},
	{Name: ScopeFeesWrite, Description: "Set and delete fee packages", Label: pageFees, Marks: []string{MarkStepUp}},
	{Name: ScopeLicenseRead, Description: "Read the license of this installation", Label: pageLicense},
}}

// ReadScopeBlock is the x-kumi-scopes block of the contract: every scope an operation of Kura requires.
func ReadScopeBlock() ScopeBlock {
	return declaredScopes
}

func listMarkedScopes(mark string) []auth.Permission {
	var marked []auth.Permission
	for _, scope := range declaredScopes.Scopes {
		if slices.Contains(scope.Marks, mark) {
			marked = append(marked, scope.Name)
		}
	}
	return marked
}

func isStepUpScope(scope string) bool {
	return slices.Contains(listMarkedScopes(MarkStepUp), auth.Permission(scope))
}

// ListMoneyScopes are the declared scopes marked money: they take only a DPoP-bound token (ADR 16, ADR 32).
func ListMoneyScopes() []auth.Permission {
	return listMarkedScopes(MarkMoney)
}

// IsMoneyScope answers whether scope moves money, by its mark here or by the floor of kumi-auth.
func IsMoneyScope(scope auth.Permission) bool {
	return slices.Contains(ListMoneyScopes(), scope) || auth.IsMoneyPermission(scope)
}
