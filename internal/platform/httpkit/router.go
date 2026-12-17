package httpkit

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"

	ledgerrest "github.com/kumi-blocks/kura/api/gen/go/ledger/v1/rest"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel/trace"
)

// NotServed fills the operations a partial server leaves out; embed it by value and they answer as unknown routes.
type NotServed struct {
	ledgerrest.ServerInterface
}

// NewRouter registers the routes of the Kura contract that server serves. server is a struct, or a pointer to one,
// that embeds the module handlers as pointers: an operation whose handler is nil, or comes only from NotServed, is not registered.
func NewRouter(logger *slog.Logger, authenticate func(http.Handler) http.Handler, server ledgerrest.ServerInterface) http.Handler {
	mux := http.NewServeMux()
	served := listServedMethods(server)
	ledgerrest.HandlerWithOptions(server, ledgerrest.StdHTTPServerOptions{
		BaseRouter: contractMux{ServeMux: mux, authenticate: authenticate, served: served},
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			serveUnbound(w, r, logger, server, err)
		},
	})
	mux.HandleFunc("GET /ledger/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		logger.InfoContext(r.Context(), "ping received")
		if err := WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "core-kura"}); err != nil {
			logger.WarnContext(r.Context(), "write response failed", "error", err)
		}
	})
	notFound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, logger, errs.Newf(errs.NotFound, "route %s %s does not exist", r.Method, r.URL.Path))
	})
	mux.Handle("/ledger/v1/", authenticate(notFound))
	mux.Handle("/", notFound)
	return mux
}

type contractMux struct {
	*http.ServeMux
	authenticate func(http.Handler) http.Handler
	served       map[string]bool
}

func (m contractMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	op, ok := findOperation(pattern)
	if !ok || !m.served[op.Method] {
		return
	}
	m.Handle(pattern, m.authenticate(http.HandlerFunc(handler)))
}

func listServedMethods(server ledgerrest.ServerInterface) map[string]bool {
	served := make(map[string]bool)
	v := reflect.ValueOf(server)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return served
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		for _, op := range contractOperations {
			served[op.Method] = true
		}
		return served
	}
	for i := range v.NumField() {
		field := v.Type().Field(i)
		if !field.Anonymous || field.Type.Kind() != reflect.Pointer || v.Field(i).IsNil() {
			continue
		}
		for _, op := range contractOperations {
			if _, ok := field.Type.MethodByName(op.Method); ok {
				served[op.Method] = true
			}
		}
	}
	return served
}

// serveUnbound runs the operation's handler when the generated wrapper cannot bind a parameter: handlers validate
// the raw request themselves, so a malformed parameter gets the same problem response as before the contract was generated.
func serveUnbound(w http.ResponseWriter, r *http.Request, logger *slog.Logger, server ledgerrest.ServerInterface, bindErr error) {
	op, ok := findOperation(r.Pattern)
	method := reflect.ValueOf(server).MethodByName(op.Method)
	if !ok || !method.IsValid() {
		WriteError(w, r, logger, errs.Wrap(errs.ValidationFailed, bindErr, "the request parameters are not valid"))
		return
	}
	args := []reflect.Value{reflect.ValueOf(w), reflect.ValueOf(r)}
	for i := len(args); i < method.Type().NumIn(); i++ {
		args = append(args, reflect.Zero(method.Type().In(i)))
	}
	method.Call(args)
}

func WriteError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	traceID := ""
	if sc := trace.SpanContextFromContext(r.Context()); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	if werr := errs.WriteProblem(w, errs.ToProblem(err, r.URL.Path, traceID)); werr != nil {
		logger.WarnContext(r.Context(), "write problem response failed", "error", werr)
	}
}

func WriteJSON(w http.ResponseWriter, status int, body any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(body)
}
