//go:build integration

package integration

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/kura/internal/platform/bootstrap"
	"github.com/kumi-blocks/kura/internal/platform/httpkit"
)

const (
	externalIssuerURL = "https://idp.example.test/realms/byoc"
	externalKeyID     = "Xk3v9QpL2m"
)

type externalIssuer struct {
	t      *testing.T
	signer jose.Signer
	jwks   *httptest.Server
}

func newExternalIssuer(t *testing.T) *externalIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: externalKeyID, Algorithm: string(jose.RS256), Use: "sig"}}}
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(set)
	}))
	t.Cleanup(jwks.Close)
	return &externalIssuer{t: t, signer: newRS256Signer(t, key), jwks: jwks}
}

func newRS256Signer(t *testing.T, key *rsa.PrivateKey) jose.Signer {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", externalKeyID))
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func (i *externalIssuer) signToken(signer jose.Signer, issuer string, extra map[string]any) string {
	i.t.Helper()
	now := time.Now()
	claims := jwt.Claims{Issuer: issuer, Subject: "service-account-kura", Audience: jwt.Audience{"kura"}, IssuedAt: jwt.NewNumericDate(now), Expiry: jwt.NewNumericDate(now.Add(5 * time.Minute))}
	raw, err := jwt.Signed(signer).Claims(claims).Claims(extra).Serialize()
	if err != nil {
		i.t.Fatal(err)
	}
	return raw
}

func TestSingleTenantKuraAcceptsTokensFromAnExternalIssuer(t *testing.T) {
	api := newCatalogAPI(t)
	issuer := newExternalIssuer(t)
	logger := slog.New(slog.DiscardHandler)
	tenancyCfg := tenancy.Config{Source: tenancy.SourceStatic, Mode: tenancy.ModeSingle, TenantID: api.tenant.ID.String(), Schema: api.tenant.Resources.Schema}
	resolver, err := tenancy.NewStaticResolver(tenancyCfg)
	if err != nil {
		t.Fatal(err)
	}
	authCfg := auth.Config{
		JWKSURL: issuer.jwks.URL, Issuer: externalIssuerURL, Audience: "kura", Leeway: 30 * time.Second,
		JWKSRefreshEvery: 10 * time.Minute, JWKSMinRefreshWait: 30 * time.Second, Profile: auth.ProfileExternal,
	}
	authenticate, _, err := bootstrap.BuildAuthentication(authCfg, tenancyCfg, resolver, logger)
	if err != nil {
		t.Fatal(err)
	}
	router := httpkit.NewRouter(logger, authenticate, &bootstrap.APIServer{QueryRoutes: bootstrap.NewQueryRoutes(api.readDB, logger)})

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	readScope := map[string]any{"scope": "openid " + string(httpkit.ScopeLedgersRead)}
	cases := []struct {
		name   string
		token  string
		status int
		code   errs.Code
	}{
		{"token without a tenant claim gets the configured tenant", issuer.signToken(issuer.signer, externalIssuerURL, readScope), http.StatusOK, ""},
		{"token with the configured tenant", issuer.signToken(issuer.signer, externalIssuerURL, map[string]any{"scope": string(httpkit.ScopeLedgersRead), "tid": api.tenant.ID.String()}), http.StatusOK, ""},
		{"token with another tenant", issuer.signToken(issuer.signer, externalIssuerURL, map[string]any{"scope": string(httpkit.ScopeLedgersRead), "tid": ids.NewV7().String()}), http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"token without the scope", issuer.signToken(issuer.signer, externalIssuerURL, map[string]any{"scope": string(httpkit.ScopeAccountsRead)}), http.StatusForbidden, errs.InsufficientScope.Code},
		{"token from another issuer", issuer.signToken(issuer.signer, "https://idp.example.test/realms/other", readScope), http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"token signed by another key with the same kid", issuer.signToken(newRS256Signer(t, otherKey), externalIssuerURL, readScope), http.StatusUnauthorized, errs.Unauthenticated.Code},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/ledgers", nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
			}
			if tc.code != "" && !hasProblemCode(rec.Body.Bytes(), tc.code) {
				t.Fatalf("body = %s", rec.Body)
			}
		})
	}
}
