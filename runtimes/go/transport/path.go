package transport

import (
	"net/url"

	"github.com/techsavvyash/groot/runtimes/go/internal/weburl"
)

// ReservedPath reports whether a path overlaps a management endpoint.
func ReservedPath(address string) bool {
	for {
		if weburl.ReservedHTTPPath(address) {
			return true
		}
		decoded, err := url.PathUnescape(address)
		if err != nil || decoded == address {
			return false
		}
		address = decoded
	}
}
