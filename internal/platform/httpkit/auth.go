package httpkit

import (
	"log/slog"
	"net/http"
	"slices"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	ScopeLedgersRead       auth.Permission = "kura:ledgers:read"
	ScopeLedgersWrite      auth.Permission = "kura:ledgers:write"
	ScopeAssetsRead        auth.Permission = "kura:assets:read"
	ScopeAssetsWrite       auth.Permission = "kura:assets:write"
	ScopeAccountsRead      auth.Permission = "kura:accounts:read"
	ScopeAccountsWrite     auth.Permission = "kura:accounts:write"
	ScopeBalancesRead      auth.Permission = "kura:balances:read"
	ScopeBalancesWrite     auth.Permission = "kura:balances:write"
	ScopeStatementsRead    auth.Permission = "kura:statements:read"
	ScopeTransactionsRead  auth.Permission = "kura:transactions:read"
	ScopeTransactionsWrite auth.Permission = "kura:transactions:write"
	ScopeHoldsRead         auth.Permission = "kura:holds:read"
	ScopeHoldsWrite        auth.Permission = "kura:holds:write"
	ScopeHoldersRead       auth.Permission = "kura:holders:read"
	ScopeHoldersWrite      auth.Permission = "kura:holders:write"
	ScopeRoutesRead        auth.Permission = "kura:routes:read"
	ScopeRoutesWrite       auth.Permission = "kura:routes:write"
	ScopeFeesRead          auth.Permission = "kura:fees:read"
	ScopeFeesWrite         auth.Permission = "kura:fees:write"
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

const unknownRoutePattern = "/kura/v1/"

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
