package httpkit

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	ledgerrest "github.com/kumi-labs/core-kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-labs/kumi-auth/go/auth"
)

const securityScheme = "bearerAuth"

// Operation is one operation of the Kura contract; Method is its name in ledgerrest.ServerInterface.
type Operation struct {
	Method  string
	Pattern string
	Scope   auth.Permission
}

var contractOperations = mustListContractOperations()

func ListOperations() []Operation {
	return slices.Clone(contractOperations)
}

func mustListContractOperations() []Operation {
	operations, err := listContractOperations()
	if err != nil {
		panic(fmt.Sprintf("read the embedded Kura contract: %v", err))
	}
	return operations
}

func listContractOperations() ([]Operation, error) {
	spec, err := ledgerrest.GetSpec()
	if err != nil {
		return nil, err
	}
	var operations []Operation
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			pattern := method + " " + path
			if op.Security == nil || len(*op.Security) != 1 || len((*op.Security)[0][securityScheme]) != 1 {
				return nil, fmt.Errorf("%s must name exactly one %s scope in its security requirement", pattern, securityScheme)
			}
			scope, err := auth.ParsePermission((*op.Security)[0][securityScheme][0])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", pattern, err)
			}
			operations = append(operations, Operation{Method: ToMethodName(op.OperationID), Pattern: pattern, Scope: scope})
		}
	}
	slices.SortFunc(operations, func(a, b Operation) int { return strings.Compare(a.Pattern, b.Pattern) })
	return operations, nil
}

// ToMethodName is the name oapi-codegen gives an operation in ledgerrest.ServerInterface.
func ToMethodName(operationID string) string {
	first, size := utf8.DecodeRuneInString(operationID)
	return string(unicode.ToUpper(first)) + operationID[size:]
}

func findOperation(pattern string) (Operation, bool) {
	i := slices.IndexFunc(contractOperations, func(op Operation) bool { return op.Pattern == pattern })
	if i < 0 {
		return Operation{}, false
	}
	return contractOperations[i], true
}
