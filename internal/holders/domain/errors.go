package domain

import (
	"github.com/kumi-labs/core-kura/api/gen/go/errcodes"
	"github.com/kumi-labs/kumi-core/go/errs"
)

var ErrUnknownHolder = define(errcodes.UnknownHolder)

func define(d errcodes.Definition) errs.Definition {
	return errs.Define(d.Code, d.Name, d.Status, d.GRPCCode, d.Title)
}
