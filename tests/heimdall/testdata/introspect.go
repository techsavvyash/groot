// A loopback-only RFC 7662 test issuer. Only the detached test process trusts
// the httptest certificate. No external accounts or production credentials.
package main

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"time"
)

func main() {
	server := httptest.NewTLSServer(http.HandlerFunc(introspect))
	defer server.Close()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile("issuer.pem", cert, 0600); err != nil {
		panic(err)
	}
	fmt.Println(server.URL + "/introspect")
	// The parent closes stdin after stopping the resource server.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func introspect(w http.ResponseWriter, r *http.Request) {
	client, secret, valid := r.BasicAuth()
	if !valid || client != "test-resource" || secret != "test-secret" ||
		r.Method != "POST" || r.URL.String() != "/introspect" ||
		r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" ||
		r.Header.Get("Cache-Control") != "no-store" || r.PostFormValue("token_type_hint") != "access_token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	now := time.Now().Unix()
	claims := map[string]any{
		"active": true, "iss": "https://auth.example.test", "aud": "https://books.example.test/mcp",
		"token_type": "Bearer", "client_id": "assistant", "sub": "external-owner",
		"exp": now + 300, "iat": now, "scope": "books.read books.split",
	}
	switch r.PostFormValue("token") {
	case "opaque.test.owner":
		if _, err := os.Stat("revoked"); err == nil {
			claims["active"] = false
		}
	case "opaque.test.limited":
		claims["scope"] = "books.read"
	case "opaque.test.reviewer":
		claims["sub"] = "external-reviewer"
	case "opaque.test.wrong-account":
		claims["sub"] = "mismatched-link"
	case "opaque.test.unlinked":
		claims["sub"] = "no-link"
	case "opaque.test.wrong-audience":
		claims["aud"] = "https://other.example.test/mcp"
	case "opaque.test.wrong-client":
		claims["client_id"] = "other"
	case "opaque.test.expired":
		claims["exp"] = now - 1
	case "opaque.test.outage":
		http.Error(w, "private-value", http.StatusServiceUnavailable)
		return
	default:
		claims = map[string]any{"active": false}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(claims)
}
