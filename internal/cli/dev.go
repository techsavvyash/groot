package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	backend "github.com/techsavvyash/groot/backends/go"
	"github.com/techsavvyash/groot/internal/filetree"
	"github.com/techsavvyash/groot/internal/live"
	"github.com/techsavvyash/groot/internal/modelquery"
	"github.com/techsavvyash/groot/internal/project"
)

const devPoll = 400 * time.Millisecond

type devRevision struct {
	dir          string
	target       *url.URL
	command      *exec.Cmd
	done         chan struct{}
	failure      error
	catalog      live.Catalog
	observations *os.File
}

func (revision *devRevision) stop() {
	if revision == nil {
		return
	}
	if revision.command != nil {
		_ = revision.command.Process.Signal(syscall.SIGTERM)
		select {
		case <-revision.done:
		case <-time.After(8 * time.Second):
			_ = revision.command.Process.Kill()
			<-revision.done
		}
	}
	if revision.observations != nil {
		revision.observations.Close()
	}
	_ = os.RemoveAll(revision.dir)
}

func runDev(manifest project.Manifest, launch launchOptions) error {
	stdio, err := launch.usesStdio(manifest)
	if err != nil {
		return err
	}
	// A stdio client owns one child session. A proxy listener or background
	// restart would break the negotiated JSON-RPC stream.
	if stdio {
		if manifest.Language == "typescript" {
			return runTypeScript("dev", false, manifest, launch)
		}
		if err := verify(true, false); err != nil {
			return err
		}
		return backend.Serve(launch.environment(manifest)...)
	}
	absolute, err := filepath.Abs(".")
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	address := os.Getenv("GROOT_ADDR")
	if address == "" {
		address = "127.0.0.1:8080"
	}
	bind, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		if manifest.Language == "go" {
			if diagnostic := verify(false, false); diagnostic != nil {
				return diagnostic
			}
		}
		return err
	}
	if !bind.IP.IsLoopback() {
		return errors.New("groot dev requires a loopback address")
	}
	listener, err := net.ListenTCP("tcp", bind)
	if err != nil {
		if manifest.Language == "go" {
			if diagnostic := verify(false, false); diagnostic != nil {
				return diagnostic
			}
		}
		return err
	}
	defer listener.Close()

	var target atomic.Pointer[url.URL]
	server, frontErrors := startDevProxy(listener, &target)
	defer server.Close()

	var active *devRevision
	var observed string
	for {
		observed, err = devFingerprint(absolute, manifest.Config.Directory)
		if err != nil {
			return err
		}
		active, err = prepareRevision(ctx, absolute, executable, manifest, launch)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		current, err := devFingerprint(absolute, manifest.Config.Directory)
		if err != nil {
			active.stop()
			return err
		}
		if current == observed {
			break
		}
		active.stop()
	}
	var workers sync.WaitGroup
	metrics := live.New(manifest.Name)
	activate := func(revision *devRevision) {
		generation := metrics.Activate(revision.catalog)
		if revision.observations != nil {
			workers.Add(1)
			go func() { defer workers.Done(); metrics.ReadGeneration(revision.observations, generation) }()
		}
	}

	defer func() { cancel(); active.stop(); workers.Wait() }()

	activate(active)
	projectRoot, err := os.OpenRoot(absolute)
	if err != nil {
		listener.Close()
		return err
	}
	defer projectRoot.Close()
	writeLive := func() {
		if active.observations == nil {
			return
		}
		if err := live.Write(projectRoot, metrics.Snapshot(time.Now())); err != nil {
			fmt.Fprintln(os.Stderr, "groot dev could not publish live observations")
		}
	}
	writeLive()
	nextLive := time.Now().Add(time.Second)

	target.Store(active.target)
	fmt.Fprintf(os.Stderr, "groot dev listening on %s\n", listener.Addr())

	type candidate struct {
		source   string
		revision *devRevision
		err      error
	}
	built := make(chan candidate)
	building := false
	ticker := time.NewTicker(devPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case failure := <-frontErrors:
			if errors.Is(failure, http.ErrServerClosed) {
				return nil
			}
			return failure
		case <-active.done:
			if ctx.Err() != nil {
				return nil
			}
			if active.failure != nil {
				return fmt.Errorf("development service exited: %w", active.failure)
			}
			return errors.New("development service exited")
		case <-ticker.C:
			if now := time.Now(); !now.Before(nextLive) {
				writeLive()
				nextLive = now.Add(time.Second)
			}
			if building {
				continue
			}
			fingerprint, err := devFingerprint(absolute, manifest.Config.Directory)
			if err != nil {
				continue
			}
			if fingerprint == observed {
				continue
			}
			observed = fingerprint
			building = true
			workers.Add(1)
			go func(source string) {
				defer workers.Done()
				current, err := project.Load(absolute)
				var next *devRevision
				if err == nil && current.Language != manifest.Language {
					err = errors.New("project language changed; restart groot dev")
				}
				if err == nil {
					next, err = prepareRevision(ctx, absolute, executable, current, launch)
				}
				select {
				case built <- candidate{source, next, err}:
				case <-ctx.Done():
					next.stop()
				}
			}(fingerprint)
		case result := <-built:
			building = false
			if result.err != nil {
				fmt.Fprintf(os.Stderr, "groot dev kept the active revision: %v\n", result.err)
				continue
			}
			current, err := devFingerprint(absolute, manifest.Config.Directory)
			if err != nil || current != result.source {
				result.revision.stop()
				continue
			}
			// Publish the ready address before draining the prior native host.
			previous := active
			active = result.revision
			activate(active)
			target.Store(result.revision.target)
			writeLive()
			workers.Add(1)
			go func() { defer workers.Done(); previous.stop() }()
			fmt.Fprintln(os.Stderr, "groot dev activated a healthy revision")
		}
	}
}

func prepareRevision(ctx context.Context, dir, executable string, manifest project.Manifest, launch launchOptions) (*devRevision, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	var owned map[string]filetree.File
	var ledger filetree.File
	if manifest.Language == "go" {
		owned, ledger, err = wireOwnership(root)
		if err != nil {
			root.Close()
			return nil, fmt.Errorf("GRT201 %w", err)
		}
	}
	stage, _, err := stageProject(dir, root, manifest.Config.Directory)
	root.Close()
	if err != nil {
		return nil, err
	}
	revision := &devRevision{dir: stage}
	fail := func(err error) (*devRevision, error) { revision.stop(); return nil, err }
	if manifest.Language == "typescript" {
		if err := os.Symlink(filepath.Join(dir, "node_modules"), filepath.Join(stage, "node_modules")); err != nil {
			return fail(err)
		}
	}
	run := func(program string, args ...string) error {
		command := exec.CommandContext(ctx, program, args...)
		command.Dir = stage
		configureDevBuildCancellation(command)
		command.Env = os.Environ()
		if manifest.Language == "go" {
			command.Env = append(command.Env, "GOWORK=off")
		}
		data, err := command.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s %s: %w\n%s", filepath.Base(program), strings.Join(args, " "), err, strings.TrimSpace(string(data)))
		}
		return nil
	}
	if manifest.Language == "go" {
		next, err := regenerateOwnedWire(ctx, dir, stage, owned, ledger)
		if err != nil {
			return fail(err)
		}
		staged, err := os.OpenRoot(stage)
		if err != nil {
			return fail(err)
		}
		err = filetree.Apply(staged, []filetree.Change{{Path: wireLedger, Old: ledger, New: wireImage(next)}})
		staged.Close()
		if err != nil {
			return fail(err)
		}
	} else if err := run(executable, "wire"); err != nil {
		return fail(err)
	}
	if err := run(executable, "check"); err != nil {
		return fail(err)
	}
	var program string
	var arguments []string
	if manifest.Language == "go" {
		program = filepath.Join(stage, ".groot-dev-service")
		if err := run("go", "build", "-o", program, "./cmd/service"); err != nil {
			return fail(err)
		}
	} else {
		if err := run("node", "node_modules/typescript/bin/tsc"); err != nil {
			return fail(err)
		}
		program, arguments = "node", []string{filepath.Join(stage, "dist", "index.js")}
	}
	inspect := exec.CommandContext(ctx, executable, "inspect", "--full")
	inspect.Dir = stage
	inspect.Env = os.Environ()
	if manifest.Language == "go" {
		inspect.Env = append(inspect.Env, "GOWORK=off")
	}
	configureDevBuildCancellation(inspect)
	projection, err := inspect.Output()
	if err != nil {
		return fail(fmt.Errorf("inspect candidate operation identifiers: %w", err))
	}
	var model modelquery.Record
	decoder := json.NewDecoder(bytes.NewReader(projection))
	decoder.UseNumber()
	if err := decoder.Decode(&model); err != nil {
		return fail(errors.New("invalid candidate operation projection"))
	}
	if err := launch.validateHosts(model); err != nil {
		return fail(err)
	}
	revision.catalog = liveCatalog(model)
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fail(err)
	}
	address := port.Addr().String()
	_ = port.Close()
	command := exec.Command(program, arguments...)
	command.Dir = dir
	command.Env = append(launch.environment(manifest), "GROOT_ADDR="+address)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	reader, writer, err := attachDevLive(command)
	if err != nil {
		return fail(err)
	}
	revision.observations = reader
	if writer != nil {
		defer writer.Close()
	}
	if err := command.Start(); err != nil {
		return fail(err)
	}
	if writer != nil {
		writer.Close()
	}
	revision.command, revision.done = command, make(chan struct{})
	go func() { revision.failure = command.Wait(); close(revision.done) }()
	revision.target = &url.URL{Scheme: "http", Host: address}
	readyCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	// Liveness alone does not mean this revision can serve requests. Use the
	// whole startup budget so slower dependency probes can complete. Never
	// accept a redirect to another listener as evidence of local readiness.
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-readyCtx.Done():
			return fail(errors.New("candidate did not become ready"))
		case <-revision.done:
			if revision.failure == nil {
				return fail(errors.New("candidate exited before becoming ready"))
			}
			return fail(fmt.Errorf("candidate exited before becoming ready: %w", revision.failure))
		case <-ticker.C:
			request, _ := http.NewRequestWithContext(readyCtx, http.MethodGet, "http://"+address+"/readyz", nil)
			response, err := client.Do(request)
			if err != nil {
				continue
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				select {
				case <-revision.done:
					return fail(errors.New("candidate exited after its readiness response"))
				default:
					return revision, nil
				}
			}
		}
	}
}

func devFingerprint(dir, configDirectory string) (string, error) {
	if manifest, err := project.Load(dir); err == nil {
		configDirectory = manifest.Config.Directory
	}
	configDirectory = filepath.ToSlash(filepath.Clean(configDirectory))
	if override := os.Getenv("GROOT_CONFIG_DIRECTORY"); override != "" && filepath.IsLocal(override) {
		configDirectory = filepath.ToSlash(filepath.Clean(override))
	}
	hash := sha256.New()
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(path, ".groot/") && path != ".groot/runtime" && !strings.HasPrefix(path, ".groot/runtime/") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		switch entry.Name() {
		case ".git", "node_modules", "vendor":
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() && (path == "dist" || path == configDirectory && path != ".") {
			return fs.SkipDir
		}
		if entry.IsDir() || !devBuildInput(path) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00%d\n", path, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	return hex.EncodeToString(hash.Sum(nil)), err
}

func devBuildInput(path string) bool {
	switch path {
	case "groot.yaml", "application.yaml", "go.mod", "go.sum", "go.work", "go.work.sum",
		"package.json", "package-lock.json", "tsconfig.json", ".npmrc", "api/openapi.json", "api/mcp.json":
		return true
	}
	name := filepath.Base(path)
	if strings.HasPrefix(name, ".env") {
		return false
	}
	if !strings.Contains(path, "/") && strings.HasPrefix(name, ".groot") && strings.HasSuffix(name, ".json") {
		return true
	}
	switch filepath.Ext(path) {
	case ".go", ".ts", ".tsx", ".mts", ".cts", ".js", ".mjs", ".cjs":
		return true
	case ".json":
		return strings.HasPrefix(path, "src/") || strings.HasPrefix(path, ".groot/runtime/")
	case ".yaml":
		return name == "groot.model.yaml"
	default:
		return false
	}
}

func liveCatalog(model modelquery.Record) live.Catalog {
	fingerprint, _ := live.Fingerprint(model)
	catalog := live.Catalog{Project: modelquery.Text(model, "name"), IRVersion: modelquery.Text(model, "irVersion"), IRSHA256: fingerprint}
	for _, operation := range modelquery.Rows(model, "operations") {
		catalog.Operations = append(catalog.Operations, modelquery.Text(operation, "id"))
	}
	for _, item := range modelquery.Rows(model, "errors") {
		catalog.Codes = append(catalog.Codes, modelquery.Text(item, "code"))
	}
	return catalog
}

func startDevProxy(listener net.Listener, target *atomic.Pointer[url.URL]) (*http.Server, <-chan error) {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target.Load())
			request.Out.Host = request.In.Host
		},
		FlushInterval: -1,
	}
	server := &http.Server{Handler: devProxyAdmission(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if target.Load() == nil {
			http.Error(w, "Development revision is preparing", http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, r)
	})), ReadHeaderTimeout: 5 * time.Second}
	results := make(chan error, 1)
	go func() { results <- server.Serve(listener) }()
	return server, results
}

func devProxyAdmission(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		address := net.ParseIP(peer)
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		host = strings.Trim(host, "[]")
		localHost := strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
		if err != nil || !address.IsLoopback() || !localHost || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		for key := range r.Header {
			key = strings.ToLower(key)
			if key == "forwarded" || key == "via" || key == "x-real-ip" || strings.HasPrefix(key, "x-forwarded-") {
				http.Error(w, "Authentication required", http.StatusUnauthorized)
				return
			}
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			parsed, err := url.Parse(origin)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || !strings.EqualFold(parsed.Host, r.Host) {
				http.Error(w, "Authentication required", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
