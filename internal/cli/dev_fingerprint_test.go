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
	write(".groot/tmp/live.json", "{}\n")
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
	handler := devProxyAdmission(next, nil)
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

func TestDevProxyDelegatesOnlyDeclaredWebOrigins(t *testing.T) {
	const trusted = "http://localhost:5173"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Groot-Dev-Probe") != "" || r.Header.Get("X-Groot-Dev-Origins") != "" {
			t.Error("forwarded a private readiness header")
		}
		if r.Header.Get("Origin") != trusted || r.Host != "127.0.0.1:8080" {
			t.Error("lost origin or public host")
		}
		w.Header().Set("X-Groot-Dev-Origins", "private")
		w.WriteHeader(204)
	}))
	defer backend.Close()
	address := backend.Listener.Addr().String()
	for _, test := range []struct {
		origin, allowed, path string
		forwarded             bool
		want                  int
	}{
		{trusted, trusted, "/v1/books", false, 204},
		{trusted, "https://other.example," + trusted, "/v1/books", false, 204},
		{trusted, "", "/v1/books", false, 401},
		{"http://localhost:5174", trusted, "/v1/books", false, 401},
		{trusted, trusted, "/v1/books", true, 401},
		{trusted, trusted, "/readyz", false, 401},
		{trusted, trusted, "/%6dcp", false, 401},
	} {
		r := httptest.NewRequest("OPTIONS", "http://127.0.0.1:8080"+test.path, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Origin", test.origin)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("X-Groot-Dev-Probe", "spoofed")
		r.Header.Set("X-Groot-Dev-Origins", "spoofed")
		if test.forwarded {
			r.Header.Set("Forwarded", "for=127.0.0.1")
		}
		w := httptest.NewRecorder()
		devRevisionProxy(address, test.allowed).ServeHTTP(w, r)
		if w.Code != test.want || w.Header().Get("X-Groot-Dev-Origins") != "" {
			t.Errorf("%+v: status %d response headers %v", test, w.Code, w.Header())
		}
	}
}
