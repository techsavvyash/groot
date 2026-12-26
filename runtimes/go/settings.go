package groot

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/techsavvyash/groot/runtimes/go/config"
	"gopkg.in/yaml.v3"
)

type deploymentProfile struct {
	Name       string
	Transports struct {
		HTTP, MCP struct{ Enabled bool }
	}
	Config struct{ Directory string }
}

func hostConfig(ctx context.Context) (Config, error) {
	var profile deploymentProfile
	profile.Transports.HTTP.Enabled = true
	profile.Transports.MCP.Enabled = true
	profile.Config.Directory = "config"
	data, err := os.ReadFile("groot.yaml")
	switch {
	case err == nil:
		if err := yaml.Unmarshal(data, &profile); err != nil || !filepath.IsLocal(profile.Config.Directory) {
			return Config{}, errors.New("groot.yaml: invalid startup settings")
		}
	case !errors.Is(err, os.ErrNotExist):
		return Config{}, errors.New("groot.yaml: could not read startup settings")
	}
	httpEnabled, err := environmentBool("GROOT_HTTP_ENABLED", profile.Transports.HTTP.Enabled)
	if err != nil {
		return Config{}, err
	}
	mcpEnabled, err := environmentBool("GROOT_MCP_ENABLED", profile.Transports.MCP.Enabled)
	if err != nil {
		return Config{}, err
	}
	stdio, err := environmentBool("GROOT_MCP_STDIO", false)
	if err != nil {
		return Config{}, err
	}
	if stdio && !mcpEnabled {
		return Config{}, errors.New("GROOT_MCP_STDIO requires MCP to be enabled")
	}
	name := os.Getenv("GROOT_NAME")
	if name == "" {
		name = profile.Name
	}
	directory := os.Getenv("GROOT_CONFIG_DIRECTORY")
	if directory == "" {
		directory = profile.Config.Directory
	}
	return Config{
		startup:          ctx,
		Name:             name,
		Addr:             os.Getenv("GROOT_ADDR"),
		DisableDocs:      os.Getenv("GROOT_ENV") == "production",
		DisableHTTP:      !httpEnabled,
		DisableMCP:       !mcpEnabled,
		MCPStdio:         stdio,
		configDirectory:  directory,
		nameFromManifest: profile.Name,
	}, nil
}

// Configure loads an application's complete configuration before a constructor
// is called. Store management stays private to the host; Wire receives Settings.
func Configure(cfg Config, groups ...*config.Schema) (Config, error) {
	return ConfigureFamilies(cfg, groups)
}

// RunConfigured validates configuration before calling a handwritten builder.
func RunConfigured(build func(Config) (*Runtime, func(), error), groups ...*config.Schema) error {
	return Run(func(cfg Config) (*Runtime, func(), error) {
		cfg, err := Configure(cfg, groups...)
		if err != nil {
			return nil, nil, err
		}
		runtime, cleanup, err := build(cfg)
		if err != nil {
			return nil, cleanup, BuildFailure()
		}
		return runtime, cleanup, nil
	})
}

// Settings returns the immutable startup snapshot used as a Wire input.
func Settings(cfg Config) config.Snapshot {
	if cfg.settings == nil {
		return config.Snapshot{}
	}
	return cfg.settings.Snapshot()
}

// ReloadConfig validates and publishes fresh values for subsequent operations.
func (rt *Runtime) ReloadConfig(ctx context.Context) error {
	if rt.settings == nil {
		return errors.New("application has no configuration declarations")
	}
	return rt.settings.Reload(ctx)
}

// TransportProfile identifies the registration roots for a native service.
type TransportProfile uint8

const (
	ProfileNone TransportProfile = iota
	ProfileHTTP
	ProfileMCP
	ProfileCombined
)

// ActiveTransports selects graph roots before any provider acquisition.
func ActiveTransports(cfg Config) TransportProfile {
	var profile TransportProfile
	if !cfg.DisableHTTP && !cfg.MCPStdio {
		profile |= ProfileHTTP
	}
	if !cfg.DisableMCP {
		profile |= ProfileMCP
	}
	return profile
}
