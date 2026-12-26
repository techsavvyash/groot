package main_test

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDevReloadRetainsLastHealthyRevision(t *testing.T) {
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("builds and signals native development processes")
	}
	framework, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	cli := filepath.Join(work, "groot")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", cli, "./cmd/groot")
	build.Dir = framework
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, output)
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GROOT_ENV", "development")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	t.Setenv("GROOT_ADDR", address)
	t.Setenv("GROOT_MCP_STDIO", "false")
	project := work
	run := func(args ...string) {
		t.Helper()
		command := exec.CommandContext(t.Context(), cli, args...)
		command.Dir = project
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("groot %v: %v\n%s", args, err, output)
		}
	}
	run("new", "--framework", framework, "quote")
	project = filepath.Join(work, "quote")
	run("generate", "service", "quote/shipping")
	run("generate", "http", "quote/shipping")
	source := filepath.Join(project, "internal/quote/app/shipping.go")
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.CreateTemp(work, "dev-log-")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	command := exec.CommandContext(t.Context(), cli, "dev")
	command.Dir, command.Stdout, command.Stderr = project, log, log
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	defer func() {
		_ = command.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("dev shutdown: %v", err)
			}
		case <-time.After(15 * time.Second):
			_ = command.Process.Kill()
			t.Error("dev process did not shut down")
		}
	}()
	waitFor := func(condition func() bool, message string) {
		t.Helper()
		until := time.Now().Add(25 * time.Second)
		for time.Now().Before(until) {
			if condition() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		logs, _ := os.ReadFile(log.Name())
		t.Fatalf("%s\n%s", message, logs)
	}
	response := func(value string) bool {
		client := http.Client{Timeout: time.Second}
		request, err := client.Post("http://"+address+"/v1/quote/shipping", "application/json", strings.NewReader(`{"value":"parcel"}`))
		if err != nil {
			return false
		}
		defer request.Body.Close()
		data, err := io.ReadAll(request.Body)
		return err == nil && request.StatusCode == http.StatusOK && bytes.Contains(data, []byte(value))
	}
	waitFor(func() bool { return response(`"result":"parcel"`) }, "initial revision did not start")
	if err := os.WriteFile(source, append(bytes.Clone(original), []byte("\nsyntax error\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	waitFor(func() bool {
		logs, _ := os.ReadFile(log.Name())
		return bytes.Contains(logs, []byte("kept the active revision"))
	}, "invalid revision was not rejected")
	if !response(`"result":"parcel"`) {
		t.Fatal("invalid source displaced the healthy revision")
	}
	updated := bytes.Replace(original, []byte("return value, ctx.Err()"), []byte(`return "new-"+value, ctx.Err()`), 1)
	if bytes.Equal(updated, original) {
		t.Fatal("starter source did not contain the expected business rule")
	}
	if err := os.WriteFile(source, updated, 0644); err != nil {
		t.Fatal(err)
	}
	waitFor(func() bool { return response(`"result":"new-parcel"`) }, "corrected revision did not activate")
}
