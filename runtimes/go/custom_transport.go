package groot

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/telemetry"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

var transportKind = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$`)

var errReservedRoute = errors.New("business routes cannot use reserved management paths")

type businessAPI struct {
	huma.API
	adapter *businessAdapter
}

func (api businessAPI) Adapter() huma.Adapter { return api.adapter }

func (api businessAPI) DocumentOperation(op *huma.Operation) {
	if api.adapter.documented == nil {
		api.adapter.documented = make(map[string]*huma.Operation)
	}
	api.adapter.documented[strings.ToUpper(op.Method)+" "+op.Path] = op
	if !op.Hidden {
		api.OpenAPI().AddOperation(op)
	}
}

type businessAdapter struct {
	huma.Adapter
	runtime    *Runtime
	documented map[string]*huma.Operation
}

func (adapter *businessAdapter) Handle(op *huma.Operation, handler func(huma.Context)) {
	pattern := strings.ToUpper(op.Method) + " " + op.Path
	direct := adapter.documented[pattern] == op
	delete(adapter.documented, pattern)
	if transport.ReservedPath(op.Path) {
		adapter.runtime.rejectedRoute.Store(true)
		return
	}
	if adapter.runtime.httpEnabled {
		adapter.runtime.applyNativeBodyLimit(op, pattern, direct)
	}
	adapter.Adapter.Handle(op, handler)
	if adapter.runtime.httpEnabled {
		adapter.runtime.businessRoutes.Store(pattern, true)
	}
	// Key by the pattern registered with humago, never by a caller's URL.
	if adapter.runtime.access.Public(explicitOperations(op.Metadata)...) {
		adapter.runtime.publicRoutes.Store(pattern, true)
	}
}

type extensionHost struct {
	runtime *Runtime
	kind    string
}

func (host extensionHost) Handle(pattern, operation string, handler http.Handler) (err error) {
	if pattern == "" || handler == nil || !operationIDPattern.MatchString(operation) {
		return errors.New("custom transport requires a native route, handler and stable operation ID")
	}
	path := pattern
	if _, address, found := strings.Cut(path, " "); found {
		path = strings.TrimSpace(address)
	}
	if !strings.HasPrefix(path, "/") {
		if _, route, found := strings.Cut(path, "/"); found {
			path = "/" + route
		}
	}
	if transport.ReservedPath(path) {
		host.runtime.rejectedRoute.Store(true)
		return errReservedRoute
	}
	defer func() {
		if recover() != nil {
			err = errors.New("custom transport route registration failed")
		}
	}()
	host.runtime.mux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, finish := host.runtime.telemetry.Start(r.Context(), host.kind, operation)
		if decision := access.Check(ctx, operation); decision != access.Allow {
			_, code, _ := decision.Public()
			outcome := telemetry.Rejected
			if decision == access.Unavailable {
				outcome = telemetry.Failed
			}
			finish(outcome, code)
			writeAccessFailure(w, decision, nil)
			return
		}
		capture := &extensionResponse{ResponseWriter: w}
		defer func() {
			if recover() != nil {
				if capture.status == 0 {
					writePublic(w, 500, "groot.internal", "Internal error")
				}
				finish(telemetry.Failed, "groot.internal")
				return
			}
			switch {
			case capture.status >= 500:
				finish(telemetry.Failed, "groot.internal")
			case capture.status >= 400:
				finish(telemetry.Rejected, "groot.invalid_request")
			default:
				finish(telemetry.Succeeded, "")
			}
		}()
		handler.ServeHTTP(capture, r.WithContext(ctx))
	}))
	host.runtime.businessRoutes.Store(pattern, true)
	if host.runtime.access.Public(operation) {
		host.runtime.publicRoutes.Store(pattern, true)
	}
	return nil
}

type extensionResponse struct {
	http.ResponseWriter
	status int
}

func (w *extensionResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *extensionResponse) WriteHeader(status int) {
	if w.status == 0 && status >= 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *extensionResponse) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(data)
}

func (rt *Runtime) mountTransports(declarations []transport.Declaration) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("custom transport mount failed")
		}
	}()
	for _, declaration := range declarations {
		if err := declaration.Mount(extensionHost{rt, declaration.Kind()}); err != nil {
			return errors.New("custom transport mount failed")
		}
	}
	rt.transports = append([]transport.Declaration(nil), declarations...)
	return nil
}

func startTransport(ctx context.Context, declaration transport.Declaration) (cleanup func(), err error) {
	defer func() {
		if recover() != nil {
			cleanup = nil
			err = errors.New("custom transport startup failed")
		}
	}()
	cleanup, err = declaration.Start(ctx)
	if err != nil {
		err = errors.New("custom transport startup failed")
	}
	return cleanup, err
}

func stopTransport(cleanup func()) {
	defer func() { _ = recover() }()
	cleanup()
}
