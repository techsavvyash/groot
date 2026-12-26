package cli

import (
	"errors"
	"strconv"
	"strings"

	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
	"github.com/techsavvyash/groot/runtimes/go/transport"
)

// A launch override belongs to this child process and its development
// revisions. Do not mutate os.Environ or change the project's defaults.
type launchOptions struct {
	selected bool
	http     bool
	mcp      bool
	stdio    bool
}

func parseLaunch(args []string) (launchOptions, error) {
	var flags launchOptions
	var mode, transports string
	for len(args) > 0 {
		key, value, inline := strings.Cut(args[0], "=")
		args = args[1:]
		if !inline && len(args) != 0 {
			value, args = args[0], args[1:]
		}
		if value == "" {
			return flags, errors.New(usage)
		}
		switch {
		case key == "--transport" && transports == "":
			transports = value
		case key == "--mcp-mode" && mode == "":
			mode = value
		default:
			return flags, errors.New(usage)
		}
	}
	if transports == "" && mode == "" {
		return flags, nil
	}
	flags.selected = true
	if transports == "" {
		transports = "mcp"
	}
	for _, name := range strings.Split(transports, ",") {
		switch {
		case name == "http" && !flags.http:
			flags.http = true
		case name == "mcp" && !flags.mcp:
			flags.mcp = true
		default:
			return flags, errors.New("--transport accepts http, mcp or http,mcp")
		}
	}
	if mode != "" && !flags.mcp {
		return flags, errors.New("--mcp-mode requires the MCP transport")
	}
	switch mode {
	case "", "http", "streamable-http":
	case "stdio":
		if flags.http {
			return flags, errors.New("stdio requires --transport=mcp without HTTP")
		}
		flags.stdio = true
	default:
		return flags, errors.New("--mcp-mode accepts http or stdio")
	}
	return flags, nil
}

func (flags launchOptions) validateHosts(model modelquery.Record) error {
	registered := map[string]bool{}
	for _, host := range modelquery.Rows(model, "hosts") {
		registered[modelquery.Text(host, "transport")] = true
	}
	if flags.http && !registered["http"] || flags.mcp && !registered["mcp"] {
		return errors.New("requested transport is missing from the application declaration")
	}
	return nil
}

func (flags launchOptions) environment(manifest project.Manifest) []string {
	env := runtimeEnvironment(manifest)
	if !flags.selected {
		return env
	}
	return append(env, "GROOT_HTTP_ENABLED="+strconv.FormatBool(flags.http),
		"GROOT_MCP_ENABLED="+strconv.FormatBool(flags.mcp),
		"GROOT_MCP_STDIO="+strconv.FormatBool(flags.stdio))
}

func (flags launchOptions) usesStdio(manifest project.Manifest) (bool, error) {
	if flags.selected {
		return flags.stdio, nil
	}
	profile, err := transport.ResolveProfile(manifest.Transports.HTTP.Enabled, manifest.Transports.MCP.Enabled)
	return profile.Stdio, err
}
