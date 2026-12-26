package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/techsavvyash/groot/internal/project"
)

const devPoll = 400 * time.Millisecond

type devRevision struct {
	dir     string
	target  *url.URL
	command *exec.Cmd
	done    chan struct{}
	failure error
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
	_ = os.RemoveAll(revision.dir)
}

func runDev(manifest project.Manifest) error {
	if manifest.Language == "go" && os.Getenv("GROOT_MCP_STDIO") == "true" {
		if err := verify(true, false); err != nil {
			return err
		}
		return serveGoStdio(manifest)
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

	var active *devRevision
	var observed string
	for {
		observed, err = devFingerprint(absolute)
		if err != nil {
			return err
		}
		active, err = prepareRevision(ctx, absolute, executable, manifest)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		current, err := devFingerprint(absolute)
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
	defer func() { cancel(); active.stop(); workers.Wait() }()

	address := os.Getenv("GROOT_ADDR")
	if address == "" {
		address = "127.0.0.1:8080"
	}
	bind, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		return err
	}
	if !bind.IP.IsLoopback() {
		return errors.New("groot dev requires a loopback address")
	}
	listener, err := net.ListenTCP("tcp", bind)
	if err != nil {
		return err
	}
	var target atomic.Pointer[url.URL]
	target.Store(active.target)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target.Load())
			request.SetXForwarded()
		},
		FlushInterval: -1,
	}
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second}
	frontErrors := make(chan error, 1)
	go func() { frontErrors <- server.Serve(listener) }()
	defer server.Close()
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
			if building {
				continue
			}
			fingerprint, err := devFingerprint(absolute)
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
					next, err = prepareRevision(ctx, absolute, executable, current)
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
			current, err := devFingerprint(absolute)
			if err != nil || current != result.source {
				result.revision.stop()
				continue
			}
			// Publish the ready address before draining the prior native host.
			target.Store(result.revision.target)
			previous := active
			active = result.revision
			workers.Add(1)
			go func() { defer workers.Done(); previous.stop() }()
			fmt.Fprintln(os.Stderr, "groot dev activated a healthy revision")
		}
	}
}

func serveGoStdio(manifest project.Manifest) error {
	return backend.Serve(runtimeEnvironment(manifest)...)
}

func prepareRevision(ctx context.Context, dir, executable string, manifest project.Manifest) (*devRevision, error) {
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
	stage, _, err := stageGoProject(dir, root, manifest.Config.Directory)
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
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fail(err)
	}
	address := port.Addr().String()
	_ = port.Close()
	command := exec.Command(program, arguments...)
	command.Dir = dir
	command.Env = append(runtimeEnvironment(manifest), "GROOT_ADDR="+address)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Start(); err != nil {
		return fail(err)
	}
	revision.command, revision.done = command, make(chan struct{})
	go func() { revision.failure = command.Wait(); close(revision.done) }()
	revision.target = &url.URL{Scheme: "http", Host: address}
	readyCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client := http.Client{Timeout: 300 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true}}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-readyCtx.Done():
			return fail(errors.New("candidate did not become healthy"))
		case <-revision.done:
			if revision.failure == nil {
				return fail(errors.New("candidate exited before becoming healthy"))
			}
			return fail(fmt.Errorf("candidate exited before becoming healthy: %w", revision.failure))
		case <-ticker.C:
			request, _ := http.NewRequestWithContext(readyCtx, http.MethodGet, "http://"+address+"/healthz", nil)
			response, err := client.Do(request)
			if err != nil {
				continue
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				select {
				case <-revision.done:
					return fail(errors.New("candidate exited after its health response"))
				default:
					return revision, nil
				}
			}
		}
	}
}

func devFingerprint(dir string) (string, error) {
	hash := sha256.New()
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch entry.Name() {
		case ".git", "node_modules", "dist", ".groot", "vendor":
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() || path == "service" || strings.HasPrefix(entry.Name(), ".groot-stage-") {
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
