//go:build linux || darwin

package upgrade

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyUpgradeDecisions(t *testing.T) {
	path, _ := installTestFile(t, "groot")
	dir := filepath.Dir(path)
	// A check never needs to acquire the installation lock, even if the
	// installed file is owned by a different package manager.
	if err := os.Mkdir(filepath.Join(dir, installLock), 0700); err != nil {
		t.Fatal(err)
	}
	client := releaseClient()
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != manifestURL {
			t.Fatal("read-only command downloaded a release")
		}
		return testResponse(200, testManifest("v0.10.0", "binary")), nil
	})
	for _, tc := range []struct {
		current string
		check   bool
		status  Status
	}{
		{"v0.9.1", true, Available},
		{"v0.10.0-rc.1", true, Available},
		{"0.0.0+abcdef", true, Available},
		{"0.0.0-dev", true, Available},
		{"v0.10.0", false, Current},
		{"v0.10.1", false, Ahead},
		{"v0.11.0-beta.1", false, Ahead},
	} {
		r, err := run(t.Context(), client, path, tc.current, "linux-arm64", tc.check)
		if err != nil || r.Status != tc.status || r.Path != path || r.CurrentVersion != tc.current || r.LatestVersion != "v0.10.0" {
			t.Fatalf("%s: %+v %v", tc.current, r, err)
		}
	}
	installTestRead(t, path, oldBinary)
	if _, err := run(t.Context(), client, path, "v0.1.0", "unsupported", false); err == nil {
		t.Fatal("unsupported platform allowed")
	}
	if _, err := run(t.Context(), client, path, "v0.1.0", "linux-arm64", false); err == nil {
		t.Fatal("unexpected executable allowed")
	}
}

func TestUpgradeTransaction(t *testing.T) {
	// Use a disposable copy of this exact Go executable. The downloaded
	// fixture has a version probe and never contacts any external service.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	const probeScript = `#!/bin/sh
test "$1" = version && test "$2" = --json || exit 2
printf '%s\n' '{"cliVersion":"v0.2.0"}'
`
	for _, mode := range []string{"success", "bad hash", "wrong version", "failed probe", "broken download", "target changed"} {
		t.Run(mode, func(t *testing.T) {
			path, _ := installTestFile(t, "groot")
			if err := os.WriteFile(path, original, 0755); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Dir(path)
			oldDigest, err := fileSHA(path)
			if err != nil {
				t.Fatal(err)
			}
			receipt := filepath.Join(dir, receiptName)
			installTestWrite(t, receipt, oldDigest+"\n", 0644)
			artifact := probeScript
			if mode == "wrong version" {
				artifact = strings.Replace(artifact, "v0.2.0", "v0.3.1", 1)
			}
			if mode == "failed probe" {
				artifact = "#!/bin/sh\nexit 1\n"
			}
			feed := testManifest("v0.2.0", artifact)
			client := releaseClient()
			calls := 0
			client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != "GET" {
					t.Fatal("unexpected method")
				}
				switch req.URL.String() {
				case manifestURL:
					return testResponse(200, feed), nil
				case releaseBase + "v0.2.0/groot-darwin-arm64":
					switch mode {
					case "bad hash":
						return testResponse(200, artifact+"# changed"), nil
					case "broken download":
						return testResponse(503, "busy"), nil
					case "target changed":
						replacement := filepath.Join(dir, "another")
						installTestWrite(t, replacement, "replacement", 0755)
						if err := os.Rename(replacement, path); err != nil {
							t.Fatal(err)
						}
					}
					return testResponse(200, artifact), nil
				default:
					return nil, fmt.Errorf("unexpected download %s", req.URL)
				}
			})
			result, err := run(t.Context(), client, path, "v0.1.0", "darwin-arm64", false)
			if calls != 2 {
				t.Fatalf("expected two requests, received %d: %v", calls, err)
			}
			installTestMissing(t, filepath.Join(dir, installLock))
			if mode == "success" {
				if err != nil || result.Status != Upgraded || result.PreviousVersion != "v0.1.0" || result.CurrentVersion != "v0.2.0" {
					t.Fatalf("upgrade: %+v %v", result, err)
				}
				installTestRead(t, path, artifact)
				installTestRead(t, receipt, installTestSum(artifact)+"\n")
				return
			}
			if err == nil {
				t.Fatalf("published failed upgrade in %s", mode)
			}
			installTestRead(t, receipt, oldDigest+"\n")
			if mode == "target changed" {
				installTestRead(t, path, "replacement")
			} else if sum, e := fileSHA(path); e != nil || sum != oldDigest {
				t.Fatal("failed upgrade changed previous file")
			}
		})
	}
}
