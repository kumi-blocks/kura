package domain

import (
	"github.com/kumi-blocks/kura/api/gen/go/errcodes"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

var ErrUnknownHolder = define(errcodes.UnknownHolder)

func define(d errcodes.Definition) errs.Definition {
	return errs.Define(d.Code, d.Name, d.Status, d.GRPCCode, d.Title)
}
