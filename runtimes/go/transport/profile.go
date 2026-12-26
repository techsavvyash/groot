package transport

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

// Profile is the effective transport selection for one process. The model
// only contains registered hosts, so deployment flags cannot invent a host.
type Profile struct {
	HTTP, MCP, Stdio bool
}

// ResolveProfile applies environment overrides before either the compiler's
// deployment preview or the host selects providers.
func ResolveProfile(httpDefault, mcpDefault bool) (Profile, error) {
	flag := func(name string, fallback bool) (bool, error) {
		raw, ok := os.LookupEnv(name)
		if !ok {
			return fallback, nil
		}
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return false, fmt.Errorf("%s must be a boolean (true or false)", name)
		}
		return value, nil
	}
	http, err := flag("GROOT_HTTP_ENABLED", httpDefault)
	if err != nil {
		return Profile{}, err
	}
	mcp, err := flag("GROOT_MCP_ENABLED", mcpDefault)
	if err != nil {
		return Profile{}, err
	}
	stdio, err := flag("GROOT_MCP_STDIO", os.Getenv("GROOT_MCP_TRANSPORT") == "stdio")
	if err != nil {
		return Profile{}, err
	}
	if stdio && !mcp {
		return Profile{}, errors.New("GROOT_MCP_STDIO requires MCP to be enabled")
	}
	return Profile{HTTP: http && !stdio, MCP: mcp, Stdio: stdio}, nil
}
