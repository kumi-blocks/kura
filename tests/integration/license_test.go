//go:build integration

package integration

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-license/go/license/licensetest"

	"github.com/kumi-blocks/kura/internal/apitypes"
)

// setTenantsEnv points TENANCY_FEED_FILE at the tenants of sharedTenants and LICENSE_FILE at the Kura license issued
// with that file, signed by a key only the returned verifier trusts.
func setTenantsEnv(t *testing.T) *license.Verifier {
	t.Helper()
	tenantsFile, licenseFile := filepath.Join(t.TempDir(), "tenants.json"), filepath.Join(t.TempDir(), "license.jwt")
	if err := sharedTenants.WriteFile(tenantsFile); err != nil {
		t.Fatal(err)
	}
	tenants, err := os.ReadFile(tenantsFile)
	if err != nil {
		t.Fatal(err)
	}
	issuer := licensetest.NewIssuer(t)
	l := licensetest.BuildLicense([]string{"kura"}, time.Now().Add(-48*time.Hour), time.Now().Add(24*time.Hour))
	l.RegistrySHA256 = license.HashRegistry(tenants)
	if err := os.WriteFile(licenseFile, issuer.Issue(t, l), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TENANCY_FEED", "file")
	t.Setenv("TENANCY_FEED_FILE", tenantsFile)
	t.Setenv("LICENSE_FILE", licenseFile)
	return issuer.BuildVerifier(t)
}

type switchableLicense struct {
	expired atomic.Bool
}

func (l *switchableLicense) RequireActive(context.Context) error {
	if l.expired.Load() {
		return errs.New(errs.LicenseExpired, "the license expired")
	}
	return nil
}

func TestAnExpiredLicenseRefusesTheLedgerButNotTheMoney(t *testing.T) {
	gate := &switchableLicense{}
	api := newRouteAPIWithLicense(t, gate)
	payer, payee := api.openAccount(true), api.openAccount(false)
	gate.expired.Store(true)

	api.expectProblem(api.send(http.MethodPost, "/kura/v1/ledgers", map[string]any{"name": "after-expiry-" + ids.NewV7().String()}), http.StatusForbidden, errs.LicenseExpired)
	legs := []apitypes.Leg{
		{AccountID: payer, Direction: "debit", Amount: "100", Asset: "BRL"},
		{AccountID: payee, Direction: "credit", Amount: "100", Asset: "BRL"},
	}
	api.expect(api.postTransaction(ids.NewV7().String(), apitypes.CreateTransactionRequest{LedgerID: api.ledger.ID, Legs: &legs}), http.StatusCreated, nil)
	alias := "@" + ids.NewV7().String()
	api.createAccount(apitypes.CreateAccountRequest{LedgerID: api.ledger.ID, Alias: alias, Name: alias})

	gate.expired.Store(false)
	api.createLedger("renewed-" + ids.NewV7().String())
}
