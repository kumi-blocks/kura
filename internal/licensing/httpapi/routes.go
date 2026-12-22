package httpapi

import (
	"context"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-license/go/license"

	"github.com/kumi-blocks/kura/internal/apitypes"
)

// StatusReader is the license of this process as it is now (kumi-license Checker).
type StatusReader interface {
	ReadStatus() license.Status
}

type LicenseRoutes struct {
	status StatusReader
	logger *slog.Logger
}

func NewLicenseRoutes(status StatusReader, logger *slog.Logger) *LicenseRoutes {
	return &LicenseRoutes{status: status, logger: logger}
}

// getLicense shows a license only where it belongs to the customer: ours has no registry_sha256 (ADR 39 section 7).
func (l *LicenseRoutes) getLicense(context.Context, *struct{}) (*licenseOutput, error) {
	status := l.status.ReadStatus()
	if status.License.RegistrySHA256 == "" {
		return nil, errs.New(errs.NotFound, "this installation has no license of its own")
	}
	return &licenseOutput{Body: apitypes.License{
		LicenseID:       status.License.ID,
		Products:        status.License.Products,
		NotBefore:       status.License.NotBefore,
		ExpiresAt:       status.License.ExpiresAt,
		DaysRemaining:   status.DaysRemaining,
		State:           apitypes.LicenseState(status.State),
		RegistryMatches: status.RegistryMatches,
	}}, nil
}
