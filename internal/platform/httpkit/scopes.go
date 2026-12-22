package httpkit

import (
	"slices"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	scopesKey = "x-kumi-scopes"
	module    = "kura"

	MarkMoney     = "money"
	MarkStepUp    = "step_up"
	MarkSeparated = "separated"
)

// PageLabel names the console page a scope serves, in both languages of the profile editor (ADR 32, 2.1).
type PageLabel struct {
	EN string `json:"en"`
	PT string `json:"pt"`
}

// customerCallers act on the tenant of their token only. An operator is a person there, in its own tenant (ADR 42).
var customerCallers = []auth.Caller{auth.CallerPerson, auth.CallerApp}

// ScopeDeclaration is one scope of the contract. Kagi builds its catalog from it (ADR 32, 2.2) and gives the scope only to
// Callers; kumi-auth refuses everybody else on its routes (ADR 42).
type ScopeDeclaration struct {
	Name        auth.Permission `json:"name"`
	Description string          `json:"description"`
	Label       PageLabel       `json:"label"`
	Callers     []auth.Caller   `json:"callers"`
	Tenant      auth.Reach      `json:"tenant"`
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
	{Name: ScopeLedgersRead, Description: "Read ledgers", Label: pageLedgers, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeLedgersWrite, Description: "Create ledgers", Label: pageLedgers, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeAssetsRead, Description: "Read assets", Label: pageAssets, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeAssetsWrite, Description: "Create assets", Label: pageAssets, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeAccountsRead, Description: "Read accounts, including the accounts of a holder", Label: pageAccounts, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeAccountsWrite, Description: "Create and update accounts", Label: pageAccounts, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeHoldersRead, Description: "Read holders", Label: pageHolders, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeHoldersWrite, Description: "Create and update holders", Label: pageHolders, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeBalancesRead, Description: "Read balances", Label: pageBalances, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeLimitsWrite, Description: "Set the overdraft limit of a balance", Label: pageBalances, Callers: customerCallers, Tenant: auth.ReachOwn, Marks: []string{MarkStepUp}},
	{Name: ScopeStatementsRead, Description: "Read account statements and the daily closes of a ledger", Label: pageStatements, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeTransactionsRead, Description: "Read transactions and scheduled transactions", Label: pageTransactions, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeTransactionsWrite, Description: "Post transactions and schedule or cancel scheduled transactions", Label: pageTransactions, Callers: customerCallers, Tenant: auth.ReachOwn, Marks: []string{MarkMoney}},
	{Name: ScopeTransactionsReverse, Description: "Reverse posted transactions", Label: pageTransactions, Callers: customerCallers, Tenant: auth.ReachOwn, Marks: []string{MarkMoney}},
	{Name: ScopeHoldsRead, Description: "Read holds", Label: pageHolds, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeHoldsWrite, Description: "Create, commit and cancel holds", Label: pageHolds, Callers: customerCallers, Tenant: auth.ReachOwn, Marks: []string{MarkMoney}},
	{Name: ScopeRoutesRead, Description: "Read routes and their versions", Label: pageRoutes, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeRoutesWrite, Description: "Create, update and delete routes", Label: pageRoutes, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeFeesRead, Description: "Read fee packages and simulate the fees of a posting", Label: pageFees, Callers: customerCallers, Tenant: auth.ReachOwn},
	{Name: ScopeFeesWrite, Description: "Set and delete fee packages", Label: pageFees, Callers: customerCallers, Tenant: auth.ReachOwn, Marks: []string{MarkStepUp}},
	{Name: ScopeLicenseRead, Description: "Read the license of this installation", Label: pageLicense, Callers: customerCallers, Tenant: auth.ReachOwn},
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
