package httpkit

import (
	"log/slog"
	"net/http"
	"slices"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	ScopeLedgersRead       auth.Permission = "ledger:ledgers:read"
	ScopeLedgersWrite      auth.Permission = "ledger:ledgers:write"
	ScopeAssetsRead        auth.Permission = "ledger:assets:read"
	ScopeAssetsWrite       auth.Permission = "ledger:assets:write"
	ScopeAccountsRead      auth.Permission = "ledger:accounts:read"
	ScopeAccountsWrite     auth.Permission = "ledger:accounts:write"
	ScopeBalancesRead      auth.Permission = "ledger:balances:read"
	ScopeBalancesWrite     auth.Permission = "ledger:balances:write"
	ScopeStatementsRead    auth.Permission = "ledger:statements:read"
	ScopeTransactionsRead  auth.Permission = "ledger:transactions:read"
	ScopeTransactionsWrite auth.Permission = "ledger:transactions:write"
	ScopeHoldsRead         auth.Permission = "ledger:holds:read"
	ScopeHoldsWrite        auth.Permission = "ledger:holds:write"
	ScopeHoldersRead       auth.Permission = "ledger:holders:read"
	ScopeHoldersWrite      auth.Permission = "ledger:holders:write"
	ScopeRoutesRead        auth.Permission = "ledger:routes:read"
	ScopeRoutesWrite       auth.Permission = "ledger:routes:write"
	ScopeFeesRead          auth.Permission = "ledger:fees:read"
	ScopeFeesWrite         auth.Permission = "ledger:fees:write"
)

// RoutePermissions is keyed by the exact ServeMux pattern and read from the security requirement of each contract
// operation; a route missing here answers 403 (deny by default).
var RoutePermissions = readRoutePermissions()

func readRoutePermissions() map[string]auth.Permission {
	permissions := make(map[string]auth.Permission, len(contractOperations))
	for _, op := range contractOperations {
		permissions[op.Pattern] = op.Scope
	}
	return permissions
}

const unknownRoutePattern = "/ledger/v1/"

func NewRoutePolicy() (*auth.RoutePolicy, error) {
	return auth.NewRoutePolicy(RoutePermissions, unknownRoutePattern)
}

// NewAuthentication verifies the token, the route scope and the tenant, then runs admission in order, with the
// verified claims and tenant in the request context: the place of the plan rate limit (ADR 02, step 4).
func NewAuthentication(verifier *auth.Verifier, resolver tenancy.Resolver, logger *slog.Logger, admission ...func(http.Handler) http.Handler) (func(http.Handler) http.Handler, error) {
	policy, err := NewRoutePolicy()
	if err != nil {
		return nil, err
	}
	authenticate := auth.NewMiddleware(verifier, policy, resolver, logger)
	return func(next http.Handler) http.Handler {
		for i := len(admission) - 1; i >= 0; i-- {
			next = admission[i](next)
		}
		return authenticate(next)
	}, nil
}

func ListScopes() []string {
	var scopes []string
	for _, p := range RoutePermissions {
		if !slices.Contains(scopes, string(p)) {
			scopes = append(scopes, string(p))
		}
	}
	slices.Sort(scopes)
	return scopes
}
