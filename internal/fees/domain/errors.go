package domain

import (
	"errors"

	"github.com/kumi-blocks/kura/internal/errcodes"

	"github.com/kumi-blocks/kura/internal/catalog/catalogapi"
)

var (
	ErrFeePackageMismatch = errcodes.FeePackageMismatch

	ErrUnknownRoute = catalogapi.ErrUnknownRoute

	// ErrFeeOverflow is a plain error: amount_overflow belongs to the ledger, which maps this to it.
	ErrFeeOverflow = errors.New("the fee overflows a 64-bit amount")
)
