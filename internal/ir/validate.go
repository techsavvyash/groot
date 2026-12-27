package ir

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	moduleID = regexp.MustCompile(`^module:[a-z][a-z0-9]*(-[a-z][a-z0-9]*)*$`)
	symbol   = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]*$`)
	badFile  = regexp.MustCompile(`[:\\\x00-\x1f]`)
)

// Validate checks canonical order, identity and ownership as well as the
// structural invariants that can be expressed by the JSON schema.
func (a Application) Validate() error {
	if a.Version != Version || (a.Language != "go" && a.Language != "typescript") || a.Modules == nil {
		return fmt.Errorf("invalid IR header or missing modules")
	}
	prevModule := ""
	for _, m := range a.Modules {
		if !moduleID.MatchString(m.ID) || m.ID <= prevModule || m.Providers == nil {
			return fmt.Errorf("invalid, duplicate or unsorted module %q", m.ID)
		}
		prevModule = m.ID
		owner := strings.TrimPrefix(m.ID, "module:") + "/"
		prevProvider := ""
		ports := map[string]string{}
		for _, p := range m.Providers {
			name, ok := strings.CutPrefix(p.ID, "provider:"+owner)
			if !ok || !symbol.MatchString(name) || p.ID <= prevProvider {
				return fmt.Errorf("invalid, duplicate or unsorted provider %q in %s", p.ID, m.ID)
			}
			prevProvider = p.ID
			if !validConstructor(p.Constructor) || p.Scope != "application" || len(p.Ports) == 0 {
				return fmt.Errorf("invalid declaration for %s", p.ID)
			}
			if p.Source.Line < 1 || p.Source.File == "." || !fs.ValidPath(p.Source.File) || badFile.MatchString(p.Source.File) {
				return fmt.Errorf("invalid source for %s", p.ID)
			}
			previous := ""
			for _, id := range p.Ports {
				rel, ok := strings.CutPrefix(id, "port:"+owner)
				direction, name, _ := strings.Cut(rel, "/")
				if !ok || (direction != "inbound" && direction != "outbound") || !symbol.MatchString(name) {
					return fmt.Errorf("invalid port %q on %s", id, p.ID)
				}
				if other, found := ports[id]; found {
					return fmt.Errorf("duplicate binding for %s on %s and %s", id, other, p.ID)
				}
				if id <= previous {
					return fmt.Errorf("unsorted port %s on %s", id, p.ID)
				}
				previous = id
				ports[id] = p.ID
			}
		}
	}
	return nil
}

// The schema's JavaScript whitespace class also includes the byte-order mark.
func validConstructor(constructor string) bool {
	return constructor != "" && utf8.ValidString(constructor) && !strings.ContainsRune(constructor, '\ufeff') &&
		strings.IndexFunc(constructor, unicode.IsSpace) < 0
}
