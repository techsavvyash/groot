package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testResponse(status int, text string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(text)), ContentLength: int64(len(text))}
}
func testManifest(version, content string) string {
	pins := map[string]string{}
	for _, p := range []string{"linux-arm64", "linux-amd64", "darwin-arm64", "darwin-amd64"} {
		pins[p] = fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	}
	data, _ := json.Marshal(manifest{Schema: 1, Version: version, SHA256: pins})
	return string(data)
}

func TestInvalidReleaseManifest(t *testing.T) {
	valid := testManifest("v1.2.3", "asset")
	for _, body := range []string{
		"", "{}", valid + valid, strings.Repeat(" ", maxManifest) + valid,
		strings.Replace(valid, `"schema":1`, `"schema":2`, 1),
		strings.Replace(valid, `"schema":1`, `"schema":1,"schema":1`, 1),
		strings.Replace(valid, `"schema":1`, `"Schema":1`, 1),
		strings.Replace(valid, `"schema":1`, `"schema":1,"url":"https://other.invalid"`, 1),
		strings.Replace(valid, "linux-amd64", "darwin-amd64", 1),
		strings.Replace(valid, "linux-amd64", "windows-amd64", 1),
		strings.Replace(valid, `"linux-amd64":"`, `"linux-amd64":"x`, 1),
		testManifest("v1", ""), testManifest("v01.2.3", ""), testManifest("1.2.3", ""),
		testManifest("v1.2.3-pre.1", ""), testManifest("v1.2.3+meta", ""), testManifest("../other", ""),
	} {
		client := releaseClient()
		client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != manifestURL {
				t.Fatalf("unexpected request to %s", r.URL)
			}
			return testResponse(200, body), nil
		})
		if _, err := latest(t.Context(), client); err == nil {
			t.Errorf("accepted invalid feed %.90q", body)
		}
	}
}

func TestFetchBoundsAndRedirects(t *testing.T) {
	asset := releaseBase + "v1.2.3/groot-darwin-arm64"
	destination := "https://release-assets.githubusercontent.com/asset?signature=secret"
	for _, tc := range []struct {
		name, source, target string
		ok                   bool
	}{
		{"release redirect", asset, destination, true},
		{"foreign host", asset, "https://other.invalid/?credential=secret", false},
		{"plaintext", asset, "http://github.com/asset", false},
		{"username", asset, "https://user@github.com/file", false},
		{"redirect loop", asset, asset, false},
		{"manifest redirect", manifestURL, destination, false},
		{"metadata 404", manifestURL, "", false},
		{"redirect failure", asset, destination, false},
		{"truncated", asset, "", false},
		{"chunked oversize", asset, "", false},
		{"known oversize", asset, "", false},
		{"empty", asset, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := releaseClient()
			calls := 0
			client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 5 {
					t.Fatal("too many requests")
				}
				if tc.target != "" && r.URL.String() == tc.source {
					res := testResponse(http.StatusFound, "")
					res.Header.Set("Location", tc.target)
					return res, nil
				}
				res := testResponse(200, "ok")
				switch tc.name {
				case "metadata 404":
					res.StatusCode = 404
				case "redirect failure":
					return nil, errors.New("no response")
				case "truncated":
					res.ContentLength = 3
				case "empty":
					res = testResponse(200, "")
				case "known oversize":
					res = testResponse(200, "1234")
				case "chunked oversize":
					res = testResponse(200, "1234")
					res.ContentLength = -1
				}
				return res, nil
			})
			err := fetch(t.Context(), client, tc.source, 3, io.Discard)
			if (err == nil) != tc.ok || err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatalf("fetch returned %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := latest(ctx, releaseClient()); !errors.Is(err, context.Canceled) {
		t.Fatalf("wanted cancellation, got %v", err)
	}
}
