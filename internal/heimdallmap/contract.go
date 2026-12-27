// Package heimdallmap reads public deployment declarations for contract export.
// It never imports or initializes the application's bootstrap or SDK client.
package heimdallmap

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/irjson"
	"github.com/techsavvyash/groot/runtimes/go/access"
)

const Public = "@public"

type Contract struct {
	PublicOperations []string
	CookieName       string
	ResourceMetadata string
}

type transport struct {
	SessionCookie        *access.SessionCookie `json:"sessionCookie"`
	MCPResource          *access.MCPResource   `json:"mcpResource"`
	WorkspaceFromRequest bool                  `json:"workspaceFromRequest"`
}

var operation = regexp.MustCompile(`^operation:[A-Za-z0-9_-]+(/[A-Za-z0-9_.-]+)+$`)

func read(root *os.Root, file string) ([]byte, error) {
	info, err := root.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("expected regular Heimdall declarations of at most 1 MiB")
	}
	f, err := filetree.Read(root, file)
	if err != nil || !f.Exists() || len(f.Data) == 0 || len(f.Data) > 1<<20 {
		return nil, errors.New("cannot read project Heimdall declaration")
	}
	return f.Data, nil
}

// Read takes only public operation IDs, the cookie name and the public MCP
// metadata URL. Permission values and trusted origins stay out of exports.
func Read(project, language string) (Contract, error) {
	dir := "internal/bootstrap"
	if language == "typescript" {
		dir = "src/bootstrap"
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		return Contract{}, err
	}
	defer root.Close()
	var c Contract
	data, err := read(root, filepath.Join(dir, "heimdall.permissions.json"))
	if err != nil {
		return Contract{}, err
	}
	if data != nil {
		var permissions map[string]any
		if irjson.Decode(data, &permissions) != nil || permissions == nil {
			return Contract{}, errors.New("invalid Heimdall permission map")
		}
		for id, value := range permissions {
			permission, ok := value.(string)
			if !ok || len(id) > 160 || !operation.MatchString(id) {
				return Contract{}, errors.New("invalid Heimdall permission map")
			}
			if permission == Public {
				c.PublicOperations = append(c.PublicOperations, id)
			}
		}
		slices.Sort(c.PublicOperations)
	}
	return readTransport(root, filepath.Join(dir, "heimdall.transport.json"), c)
}

// CheckTransport also runs before startup if the application builds its
// permission map in Go or TypeScript instead of from a JSON file.
func CheckTransport(root *os.Root, file string) error {
	_, err := readTransport(root, file, Contract{})
	return err
}

func readTransport(root *os.Root, file string, c Contract) (Contract, error) {
	data, err := read(root, file)
	if err != nil {
		return Contract{}, err
	}
	if data != nil {
		var config transport
		var keys map[string]any
		invalid := errors.New("invalid heimdall.transport.json, check the browser cookie, trusted origins, MCP resource and authorization servers")
		if irjson.Decode(data, &config) != nil || irjson.Decode(data, &keys) != nil || keys == nil {
			return Contract{}, invalid
		}
		for _, field := range keys {
			if field == nil {
				return Contract{}, invalid
			}
			// encoding/json treats a null optional array like an absent
			// array. The TypeScript runtime distinguishes these cases.
			if group, ok := field.(map[string]any); ok {
				for _, setting := range group {
					if setting == nil {
						return Contract{}, invalid
					}
				}
			}
		}
		if cookie := config.SessionCookie; cookie != nil {
			if cookie.Validate() != nil {
				return Contract{}, invalid
			}
			c.CookieName = cookie.Name
		}
		if resource := config.MCPResource; resource != nil {
			if resource.Validate() != nil {
				return Contract{}, invalid
			}
			c.ResourceMetadata = resource.MetadataURL()
		}
	}
	return c, nil
}
