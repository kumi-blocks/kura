package httpkit

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	securityScheme   = "bearerAuth"
	surfaceExtension = "x-kumi-surface"

	SurfaceWrite = "write"
	SurfaceQuery = "query"
)

// Operation is one operation of the Kura contract; Method is its name in ledgerrest.ServerInterface.
type Operation struct {
	Method  string
	Pattern string
	Scope   auth.Permission
	Surface string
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
			surface, err := readSurface(method, op.Extensions[surfaceExtension])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", pattern, err)
			}
			operations = append(operations, Operation{Method: ToMethodName(op.OperationID), Pattern: pattern, Scope: scope, Surface: surface})
		}
	}
	slices.SortFunc(operations, func(a, b Operation) int { return strings.Compare(a.Pattern, b.Pattern) })
	return operations, nil
}

// readSurface checks the rule the edge routes by: every GET is a query, answered by the query-api from the
// read model, and every other method is a write, answered by the ledger-api.
func readSurface(method string, extension any) (string, error) {
	surface, ok := extension.(string)
	if !ok {
		return "", fmt.Errorf("%s must be write or query", surfaceExtension)
	}
	want := SurfaceWrite
	if method == http.MethodGet {
		want = SurfaceQuery
	}
	if surface != want {
		return "", fmt.Errorf("%s is %q, but a %s is %q: the edge routes GET to the query-api and the rest to the ledger-api", surfaceExtension, surface, method, want)
	}
	return surface, nil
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
