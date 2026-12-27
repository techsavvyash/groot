// Package weburl validates trusted browser and OAuth deployment settings.
package weburl

import (
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// ReservedHTTPPath recognizes management and MCP endpoints in a decoded path.
func ReservedHTTPPath(address string) bool {
	clean := path.Clean(address)
	for _, root := range []string{"/healthz", "/readyz", "/openapi.json", "/docs", "/mcp", "/.well-known/oauth-protected-resource"} {
		if clean == root || strings.HasPrefix(clean, root+"/") {
			return true
		}
	}
	return false
}

// Valid accepts canonical HTTPS deployment URLs, optionally restricted to origins.
func Valid(value string, origin bool) bool {
	return valid(value, "https", origin)
}

// LoopbackOrigin accepts canonical HTTP origins used for local development.
func LoopbackOrigin(value string) bool {
	if !valid(value, "http", true) {
		return false
	}
	u, _ := url.Parse(value)
	host := u.Hostname()
	address, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && address.IsLoopback()
}

func valid(value, scheme string, origin bool) bool {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != scheme || u.Hostname() == "" || u.User != nil ||
		len(value) > 2048 || strings.ContainsAny(value, "?#\\") || u.String() != value {
		return false
	}
	// Match the serialized URL used by browsers and the Effect runtime.
	// In particular, do not advertise an issuer or trust an origin whose
	// host, default port, or path normalizes to a different value.
	if (origin && u.Path != "") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || (scheme == "https" && n == 443) || (scheme == "http" && n == 80) || port[0] == '0' {
			return false
		}
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == "" && ip.String() == host && ip.Is6() == strings.HasPrefix(u.Host, "[")
	}
	if strings.HasPrefix(u.Host, "[") || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	last := labels[len(labels)-1]
	return strings.ContainsAny(last, "abcdefghijklmnopqrstuvwxyz") && !strings.HasPrefix(last, "0x")
}
