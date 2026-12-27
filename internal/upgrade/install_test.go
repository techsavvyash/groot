//go:build darwin || linux

package upgrade

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestRecognizeGoInstallOverCurl(t *testing.T) {
	const module = "github.com/techsavvyash/groot"
	installed := debug.BuildInfo{
		Path: module + "/cmd/groot",
		Main: debug.Module{Path: module, Version: "v0.1.0", Sum: "h1:L6TlfWykWsP+Jpf6V+o8t+IZxY/N6FG7aYMsVXG/uII="},
	}
	if !installedByGo(&installed) {
		t.Fatal("expected public Go installation")
	}
	for _, edit := range []func(*debug.BuildInfo){
		func(i *debug.BuildInfo) { i.Path = "example.com/other" },
		func(i *debug.BuildInfo) { i.Main.Path = "example.com/other" },
		func(i *debug.BuildInfo) { i.Main.Replace = &debug.Module{} },
		func(i *debug.BuildInfo) { i.Main.Version = "(devel)" },
		func(i *debug.BuildInfo) { i.Main.Sum = "" },
		func(i *debug.BuildInfo) { i.Main.Sum = "h1:abc" },
	} {
		local := installed
		edit(&local)
		if installedByGo(&local) {
			t.Fatal("accepted a non-module installation")
		}
	}
}

const (
	oldBinary = "original Groot binary"
	newBinary = "replacement Groot binary"
)

func installTestSum(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

func installTestFile(t *testing.T, name string) (string, os.FileInfo) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, name)
	installTestWrite(t, filename, oldBinary, 0750)
	info, err := os.Lstat(filename)
	if err != nil {
		t.Fatal(err)
	}
	return filename, info
}

func installTestWrite(t *testing.T, name, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func installTestRead(t *testing.T, name, want string) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil || string(data) != want {
		t.Fatalf("unexpected contents for %s: %q (%v)", filepath.Base(name), data, err)
	}
}

func installTestMissing(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, got %v", name, err)
	}
}

func installTestPrepare(ctx context.Context, filename string) error {
	if _, err := os.Lstat(filename); !errors.Is(err, os.ErrNotExist) {
		return errors.New("prepare expected a missing destination")
	}
	return os.WriteFile(filename, []byte(newBinary), 0755)
}

func TestInstallPublishesBinaryAndReceipt(t *testing.T) {
	for _, name := range []string{"groot", "review-tool"} {
		t.Run(name, func(t *testing.T) {
			filename, info := installTestFile(t, name)
			dir := filepath.Dir(filename)
			receipt := filepath.Join(dir, receiptName)
			if name != "groot" {
				installTestWrite(t, receipt, "unrelated receipt", 0600)
			}
			if err := install(t.Context(), filename, info, installTestSum(oldBinary), installTestSum(newBinary), installTestPrepare); err != nil {
				t.Fatal(err)
			}
			installTestRead(t, filename, newBinary)
			final, err := os.Lstat(filename)
			if err != nil || final.Mode() != info.Mode() || os.SameFile(info, final) {
				t.Fatalf("upgrade did not replace the binary with preserved permissions: %v %v", final, err)
			}
			record := installTestSum(newBinary) + "\n"
			if name != "groot" {
				record = "unrelated receipt"
			}
			installTestRead(t, receipt, record)
			installTestMissing(t, filepath.Join(dir, installLock))
		})
	}
}

func TestInstallRejectsChangesAndUnsafeFiles(t *testing.T) {
	for _, scenario := range []string{"receipt symlink", "receipt mismatch", "binary symlink", "shared binary", "receipt changed", "binary changed", "staged symlink", "staged checksum", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			filename, info := installTestFile(t, "groot")
			dir := filepath.Dir(filename)
			receipt := filepath.Join(dir, receiptName)
			oldSHA := installTestSum(oldBinary)
			other := filepath.Join(dir, "unrelated")
			installTestWrite(t, other, oldBinary, 0755)
			symlink := func(target, link string) {
				t.Helper()
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "receipt symlink":
				symlink(other, receipt)
			case "receipt mismatch":
				installTestWrite(t, receipt, installTestSum("unrelated receipt")+"\n", 0600)
			case "binary symlink":
				if err := os.Remove(filename); err != nil {
					t.Fatal(err)
				}
				symlink(other, filename)
			case "shared binary":
				if err := os.Link(filename, filepath.Join(dir, "linked")); err != nil {
					t.Fatal(err)
				}
			default:
				installTestWrite(t, receipt, oldSHA+"\n", 0600)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := install(ctx, filename, info, oldSHA, installTestSum(newBinary), func(ctx context.Context, stage string) error {
				switch scenario {
				case "receipt changed":
					installTestWrite(t, receipt, "new external receipt", 0600)
				case "binary changed":
					installTestWrite(t, filename, "new external binary", 0750)
				case "staged symlink":
					symlink(other, stage)
					return nil
				case "staged checksum":
					installTestWrite(t, stage, oldBinary, 0755)
					return nil
				case "cancelled":
					cancel()
				default:
					t.Fatal("prepared an invalid target")
				}
				return installTestPrepare(ctx, stage)
			})
			if err == nil {
				t.Fatal("unsafe upgrade succeeded")
			}
			if scenario == "cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatalf("expected cancellation, got %v", err)
			}
			installTestRead(t, other, oldBinary)
			binary := oldBinary
			if scenario == "binary changed" {
				binary = "new external binary"
			}
			installTestRead(t, filename, binary)
			switch scenario {
			case "receipt changed":
				installTestRead(t, receipt, "new external receipt")
			case "receipt mismatch":
				installTestRead(t, receipt, installTestSum("unrelated receipt")+"\n")
			case "receipt symlink":
				installTestRead(t, receipt, oldBinary)
			case "binary symlink", "shared binary":
				installTestMissing(t, receipt)
			default:
				installTestRead(t, receipt, oldSHA+"\n")
			}
			installTestMissing(t, filepath.Join(dir, installLock))
		})
	}
}

func TestInstallExcludesConcurrentInstaller(t *testing.T) {
	filename, info := installTestFile(t, "groot")
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		finished <- install(t.Context(), filename, info, installTestSum(oldBinary), installTestSum(newBinary),
			func(ctx context.Context, stage string) error {
				close(entered)
				<-release
				return installTestPrepare(ctx, stage)
			})
	}()
	select {
	case <-entered:
	case err := <-finished:
		t.Fatalf("first installer did not start: %v", err)
	}
	err := install(t.Context(), filename, info, installTestSum(oldBinary), installTestSum(newBinary), installTestPrepare)
	close(release)
	if firstErr := <-finished; firstErr != nil {
		t.Fatal(firstErr)
	}
	if err == nil || !strings.Contains(err.Error(), "another installer") {
		t.Fatalf("second installer returned %v", err)
	}
}

func TestInstallAdoptsSourceInstallOnlyWhenIdle(t *testing.T) {
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin, lib := filepath.Join(prefix, "bin"), filepath.Join(prefix, "lib", "groot")
	for _, dir := range []string{bin, lib} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	name := filepath.Join(bin, "groot")
	marker := filepath.Join(lib, "INSTALLATION")
	installTestWrite(t, name, oldBinary, 0755)
	installTestWrite(t, marker, "Groot toolkit installation v1\n", 0644)
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(lib, ".install-lock")
	if err := os.Mkdir(lock, 0755); err != nil {
		t.Fatal(err)
	}
	err = install(t.Context(), name, info, installTestSum(oldBinary), installTestSum(newBinary), installTestPrepare)
	if err == nil || !strings.Contains(err.Error(), "another installer") {
		t.Fatalf("legacy lock returned %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := install(t.Context(), name, info, installTestSum(oldBinary), installTestSum(newBinary), installTestPrepare); err != nil {
		t.Fatal(err)
	}
	installTestRead(t, marker, "Groot toolkit installation v1\n")
	installTestRead(t, name, newBinary)
	installTestRead(t, filepath.Join(bin, receiptName), installTestSum(newBinary)+"\n")
}

func TestPublishInstallRestoresReceiptOnFailedRename(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			filename, _ := installTestFile(t, "groot")
			root, err := os.OpenRoot(filepath.Dir(filename))
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := root.Mkdir(installLock, 0700); err != nil {
				t.Fatal(err)
			}
			recorded := installTestSum(oldBinary) + "\n"
			var prior installReceipt
			receipt := filepath.Join(root.Name(), receiptName)
			if existing {
				installTestWrite(t, receipt, recorded, 0600)
				prior, err = readInstallReceipt(root, installTestSum(oldBinary))
				if err != nil {
					t.Fatal(err)
				}
				installTestWrite(t, filepath.Join(root.Name(), installLock, "previous"), recorded, 0600)
			}
			installTestWrite(t, filepath.Join(root.Name(), installLock, "receipt"), installTestSum(newBinary)+"\n", 0644)
			dir, err := root.Open(".")
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			// No download exists, so the binary rename must fail after the receipt was published.
			if err := publishInstall(t.Context(), root, dir, "groot", prior); err == nil {
				t.Fatal("published a nonexistent binary")
			}
			installTestRead(t, filename, oldBinary)
			if existing {
				installTestRead(t, receipt, recorded)
			} else {
				installTestMissing(t, receipt)
			}
		})
	}
}
