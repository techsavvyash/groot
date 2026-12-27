package transport

import (
	"net/url"
	"path"
	"strings"
)

// ReservedPath reports whether a path overlaps a management endpoint.
func ReservedPath(address string) bool {
	for {
		clean := path.Clean(address)
		for _, root := range []string{"/healthz", "/readyz", "/openapi.json", "/docs", "/mcp", "/.well-known/oauth-protected-resource"} {
			if clean == root || strings.HasPrefix(clean, root+"/") {
				return true
			}
		}
		decoded, err := url.PathUnescape(address)
		if err != nil || decoded == address {
			return false
		}
		address = decoded
	}
}
