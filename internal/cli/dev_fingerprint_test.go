package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDevFingerprintIgnoresLogsAndDeploymentValues(t *testing.T) {
	dir := t.TempDir()
	write := func(path, contents string) {
		t.Helper()
		name := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("groot.yaml", "version: 1\nname: watch\nlanguage: go\nconfig:\n  directory: deployment/values\n")
	write("app.go", "package watch\n")
	original, err := devFingerprint(dir, "config")
	if err != nil {
		t.Fatal(err)
	}
	write("local.log", "writing a diagnostic\n")
	write(".env", "SECRET=canary\n")
	write(".groot/live.json", "{}\n")
	write("deployment/values/debug.go", "ignored configuration directory\n")
	got, err := devFingerprint(dir, "config")
	if err != nil || got != original {
		t.Fatalf("non-source files changed fingerprint: %v", err)
	}
	write("app.go", "package watch\nvar Changed = true\n")
	got, err = devFingerprint(dir, "config")
	if err != nil || got == original {
		t.Fatalf("source edit failed to change fingerprint: %v", err)
	}
	for _, language := range []string{"go", "typescript"} {
		before := got
		write(heimdallMapPath(language), "{}")
		got, err = devFingerprint(dir, "config")
		if err != nil || got == before {
			t.Fatalf("%s permission map failed to change fingerprint: %v", language, err)
		}
	}
}

func TestDevProxyRejectsSpoofedForwarding(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	handler := devProxyAdmission(next)
	for name, configure := range map[string]func(*http.Request){
		"direct":    func(r *http.Request) { r.RemoteAddr = "127.0.0.1:1234" },
		"forwarded": func(r *http.Request) { r.RemoteAddr = "127.0.0.1:1234"; r.Header.Set("X-Forwarded-For", "127.0.0.1") },
		"external":  func(r *http.Request) { r.RemoteAddr = "198.51.100.30:1234" },
		"rebound":   func(r *http.Request) { r.RemoteAddr = "127.0.0.1:1234"; r.Host = "example.test" },
	} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil)
			configure(request)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			want := http.StatusUnauthorized
			if name == "direct" {
				want = http.StatusNoContent
			}
			if response.Code != want {
				t.Fatalf("status %d, want %d", response.Code, want)
			}
		})
	}
}
