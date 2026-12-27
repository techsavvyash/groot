package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"time"

	"github.com/techsavvyash/groot/internal/irjson"
	"golang.org/x/mod/semver"
)

const (
	manifestURL = "https://groot.techsavvyash.dev/cli/latest.json"
	releaseBase = "https://github.com/techsavvyash/groot/releases/download/"
	maxManifest = 16 << 10
	maxBinary   = 128 << 20
)

type manifest struct {
	Schema  int               `json:"schema"`
	Version string            `json:"version"`
	SHA256  map[string]string `json:"sha256"`
}

var checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func supported(platform string) bool {
	switch platform {
	case "linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64":
		return true
	}
	return false
}

func releaseClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// The feed is served directly. GitHub redirects release downloads
			// to its own asset host with a short-lived signed URL.
			if len(via) >= 4 || via[0].URL.Host != "github.com" || req.URL.Scheme != "https" ||
				req.URL.User != nil || (req.URL.Host != "github.com" && req.URL.Host != "release-assets.githubusercontent.com") {
				return errors.New("unexpected release download redirect")
			}
			return nil
		},
	}
}

func fetch(ctx context.Context, client *http.Client, address string, maxSize int64, dst io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "groot-upgrade")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Do not copy GitHub's signed redirect URL into logs.
		var remote *url.Error
		if errors.As(err, &remote) {
			err = remote.Err
		}
		return fmt.Errorf("request to %s failed: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned HTTP %d", req.URL.Host, resp.StatusCode)
	}
	if resp.ContentLength > maxSize {
		return errors.New("release response exceeds size limit")
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return err
	}
	if n > maxSize {
		return errors.New("release response exceeds size limit")
	}
	if n == 0 || (resp.ContentLength >= 0 && resp.ContentLength != n) {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func latest(ctx context.Context, client *http.Client) (manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var data bytes.Buffer
	if err := fetch(ctx, client, manifestURL, maxManifest, &data); err != nil {
		return manifest{}, fmt.Errorf("check the latest Groot release: %w", err)
	}
	var m manifest
	if err := irjson.Decode(data.Bytes(), &m); err != nil || m.Schema != 1 || !semver.IsValid(m.Version) ||
		semver.Canonical(m.Version) != m.Version || semver.Prerelease(m.Version) != "" || len(m.SHA256) != 4 {
		return manifest{}, errors.New("invalid Groot release manifest")
	}
	for platform, pin := range m.SHA256 {
		if !supported(platform) || !checksumPattern.MatchString(pin) {
			return manifest{}, errors.New("invalid platform or SHA-256 in Groot release manifest")
		}
	}
	return m, nil
}

func download(ctx context.Context, client *http.Client, m manifest, platform, stage string) error {
	// The manifest supplies a stable tag and pins, never a download URL.
	address := releaseBase + m.Version + "/groot-" + platform
	file, err := os.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	err = fetch(ctx, client, address, maxBinary, io.MultiWriter(file, h))
	if err == nil && fmt.Sprintf("%x", h.Sum(nil)) != m.SHA256[platform] {
		err = errors.New("downloaded Groot SHA-256 does not match the published checksum")
	}
	if err == nil {
		err = file.Chmod(0700)
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("download Groot %s for %s: %w", m.Version, platform, err)
	}
	return nil
}
