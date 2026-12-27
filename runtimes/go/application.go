package groot

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/techsavvyash/groot/runtimes/go/access"
	"github.com/techsavvyash/groot/runtimes/go/telemetry"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

// Application explicitly selects the modules and hosts in a native service.
type Application struct {
	Name           string
	Modules        []Module
	Transports     []transport.Declaration
	Access         *access.Policy
	Limits         Limits
	HTTPMiddleware []func(http.Handler) http.Handler
	CORS           *CORS
	Readiness      []ReadyCheck
	Telemetry      telemetry.Options
}

func Modules(modules ...Module) []Module { return append([]Module(nil), modules...) }
func Transports(transports ...transport.Declaration) []transport.Declaration {
	return append([]transport.Declaration(nil), transports...)
}

// Registration identifies a native callback. Reading a declaration does not
// mount the handler or construct its dependencies.
type Registration struct{ function any }

func registrations(entries ...any) []Registration {
	result := make([]Registration, 0, len(entries))
	for _, entry := range entries {
		result = append(result, Registration{function: entry})
	}
	return result
}

func HTTP(entries ...any) []Registration { return registrations(entries...) }
func MCP(entries ...any) []Registration  { return registrations(entries...) }

// RunApplication validates the native host availability before starting the
// generated graph. Deployment profiles may disable declared transports.
func RunApplication(app Application, build func(Config) (*Runtime, func(), error)) error {
	hosts := map[string]bool{}
	for _, entry := range app.Transports {
		kind := entry.Kind()
		if !transportKind.MatchString(kind) || hosts[kind] {
			return errors.New("invalid or duplicate application transport")
		}
		hosts[kind] = true
	}
	modules := map[string]bool{}
	for _, module := range app.Modules {
		if module.Name == "" || modules[module.Name] {
			return errors.New("invalid or duplicate application module")
		}
		modules[module.Name] = true
	}
	if app.Access != nil {
		if err := app.Access.Validate(); err != nil {
			return err
		}
	}
	return Run(func(cfg Config) (*Runtime, func(), error) {
		if cfg.nameFromManifest != "" && cfg.nameFromManifest != app.Name {
			return nil, nil, errors.New("application name disagrees with groot.yaml")
		}
		for _, host := range []struct {
			name    string
			enabled bool
		}{{"http", !cfg.DisableHTTP}, {"mcp", !cfg.DisableMCP}} {
			if host.enabled && !hosts[host.name] {
				return nil, nil, fmt.Errorf("deployment enables %s but the application does not declare that host", host.name)
			}
		}
		if cfg.Name == "" {
			cfg.Name = app.Name
		}
		cfg.Access = app.Access
		cfg.Limits = app.Limits
		cfg.HTTPMiddleware = app.HTTPMiddleware
		cfg.CORS = app.CORS
		cfg.Readiness = append([]ReadyCheck(nil), app.Readiness...)
		cfg.Telemetry = app.Telemetry
		runtime, cleanup, err := build(cfg)
		if err != nil || runtime == nil {
			return runtime, cleanup, err
		}
		if err := runtime.mountTransports(app.Transports); err != nil {
			return nil, cleanup, err
		}
		return runtime, cleanup, nil
	})
}
