package domain

import (
	"errors"

	"github.com/kumi-labs/core-kura/api/gen/go/errcodes"
	"github.com/kumi-labs/kumi-core/go/errs"

	"github.com/kumi-labs/core-kura/internal/catalog/catalogapi"
)

var (
	ErrFeePackageMismatch = define(errcodes.FeePackageMismatch)

	ErrUnknownRoute = catalogapi.ErrUnknownRoute

	// ErrFeeOverflow is a plain error: amount_overflow belongs to the ledger, which maps this to it.
	ErrFeeOverflow = errors.New("the fee overflows a 64-bit amount")
)

func define(d errcodes.Definition) errs.Definition {
	return errs.Define(d.Code, d.Name, d.Status, d.GRPCCode, d.Title)
}
