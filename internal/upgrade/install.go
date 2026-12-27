//go:build darwin || linux

package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"

	"golang.org/x/mod/semver"
	"golang.org/x/sys/unix"
)

const (
	installLock = ".groot-install-lock"
	receiptName = ".groot-binary.sha256"
)

func install(ctx context.Context, executable string, expected os.FileInfo, currentSHA, newSHA string, prepare func(context.Context, string) error) error {
	if !filepath.IsAbs(executable) || filepath.Clean(executable) != executable || expected == nil ||
		!checksumPattern.MatchString(currentSHA) || !checksumPattern.MatchString(newSHA) {
		return errors.New("invalid Groot upgrade target or checksum")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, name := filepath.Dir(executable), filepath.Base(executable)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return errors.New("Groot upgrade requires a resolved installation directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	parent, err := root.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := checkInstallManagers(dir); err != nil {
		return err
	}
	if err := root.Mkdir(installLock, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("another installer is using %s", dir)
		}
		return fmt.Errorf("lock Groot installation: %w", err)
	}
	lock, err := root.OpenRoot(installLock)
	if err != nil {
		_ = root.Remove(installLock)
		return err
	}
	defer lock.Close()
	lockInfo, err := lock.Stat(".")
	if err != nil {
		_ = root.Remove(installLock)
		return err
	}
	lockMatches := func() bool {
		info, err := root.Lstat(installLock)
		return err == nil && info.IsDir() && os.SameFile(lockInfo, info)
	}
	defer func() {
		for _, file := range []string{"download", "receipt", "previous"} {
			_ = lock.Remove(file)
		}
		if lockMatches() {
			_ = root.Remove(installLock)
		}
	}()
	if err := verifyInstallFile(root, parent, name, expected, currentSHA); err != nil {
		return err
	}
	var prior installReceipt
	if name == "groot" {
		prior, err = readInstallReceipt(root, currentSHA)
		if err != nil {
			return err
		}
	}
	if err := prepare(ctx, filepath.Join(dir, installLock, "download")); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	staged, err := checkInstallBinary(lock, "download", nil, newSHA)
	if err != nil {
		return fmt.Errorf("validate downloaded Groot: %w", err)
	}
	defer staged.Close()
	stagedInfo, err := staged.Stat()
	if err != nil {
		return err
	}
	currentGroup := expected.Sys().(*syscall.Stat_t).Gid
	if stagedInfo.Sys().(*syscall.Stat_t).Gid != currentGroup {
		if err := staged.Chown(-1, int(currentGroup)); err != nil {
			return fmt.Errorf("preserve Groot group ownership: %w", err)
		}
	}
	if err := staged.Chmod(expected.Mode().Perm()); err != nil {
		return err
	}
	if err := staged.Sync(); err != nil {
		return err
	}
	stagedInfo, err = staged.Stat()
	if err != nil {
		return err
	}
	if name == "groot" {
		if err := stageInstallReceipt(lock, "receipt", newSHA+"\n", prior.mode()); err != nil {
			return err
		}
		if prior.info != nil {
			if err := stageInstallReceipt(lock, "previous", prior.text, prior.mode()); err != nil {
				return err
			}
		}
	}

	if !lockMatches() {
		return errors.New("Groot install lock changed during upgrade")
	}
	if err := checkInstallManagers(dir); err != nil {
		return err
	}
	if err := verifyInstallFile(root, parent, name, expected, currentSHA); err != nil {
		return err
	}
	if name == "groot" {
		next, err := readInstallReceipt(root, currentSHA)
		if err != nil {
			return err
		}
		if !prior.same(next) {
			return errors.New("Groot installation receipt changed during upgrade")
		}
	}
	rechecked, err := checkInstallBinary(lock, "download", stagedInfo, newSHA)
	if err != nil {
		return fmt.Errorf("revalidate downloaded Groot: %w", err)
	}
	if err := rechecked.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publishInstall(ctx, root, parent, name, prior)
}

func checkInstallManagers(dir string) error {
	for _, entry := range []struct{ path, reason string }{
		{"../INSTALL_RECEIPT.json", "upgrade this Groot installation using its package manager"},
		{"../lib/groot/.install-lock", "another installer is updating this Groot installation"},
	} {
		_, err := os.Lstat(filepath.Join(dir, entry.path))
		if err == nil {
			return errors.New(entry.reason)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func verifyInstallFile(root *os.Root, parent *os.File, name string, expected os.FileInfo, digest string) error {
	pathInfo, err := os.Lstat(root.Name())
	if err != nil {
		return err
	}
	parentInfo, err := parent.Stat()
	if err != nil {
		return err
	}
	if !pathInfo.IsDir() || !os.SameFile(pathInfo, parentInfo) {
		return errors.New("Groot installation directory changed during upgrade")
	}
	file, err := checkInstallBinary(root, name, expected, digest)
	if err != nil {
		return fmt.Errorf("validate installed Groot: %w", err)
	}
	return file.Close()
}

func checkInstallBinary(root *os.Root, name string, expected os.FileInfo, digest string) (*os.File, error) {
	file, info, err := openInstallFile(root, name)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0111 == 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 ||
		(expected != nil && (!os.SameFile(expected, info) || info.Mode() != expected.Mode())) {
		file.Close()
		return nil, errors.New("unsafe or changed Groot executable")
	}
	sum := sha256.New()
	_, err = io.Copy(sum, file)
	if err == nil && fmt.Sprintf("%x", sum.Sum(nil)) != digest {
		err = errors.New("Groot executable checksum does not match")
	}
	if err == nil {
		err = verifyStagedInstall(root, file)
	}
	if after, statErr := file.Stat(); err == nil {
		if statErr != nil {
			err = statErr
		} else if after.Size() != info.Size() || after.ModTime() != info.ModTime() || after.Mode() != info.Mode() {
			err = errors.New("Groot file changed during validation")
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func openInstallFile(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := safeInstallInfo(file)
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func safeInstallInfo(file *os.File) (os.FileInfo, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("Groot upgrade requires a regular, singly linked file owned by the current user")
	}
	return info, nil
}

func verifyStagedInstall(root *os.Root, file *os.File) error {
	info, err := safeInstallInfo(file)
	if err != nil {
		return err
	}
	entry, err := root.Lstat(file.Name())
	if err != nil {
		return err
	}
	if !entry.Mode().IsRegular() || !os.SameFile(entry, info) {
		return errors.New("Groot file changed during upgrade")
	}
	return nil
}

type installReceipt struct {
	info os.FileInfo
	text string
}

func (receipt installReceipt) mode() os.FileMode {
	if receipt.info != nil {
		return receipt.info.Mode().Perm()
	}
	return 0644
}

func (receipt installReceipt) same(other installReceipt) bool {
	if receipt.info == nil || other.info == nil {
		return receipt.info == nil && other.info == nil
	}
	return os.SameFile(receipt.info, other.info) && receipt.info.Mode() == other.info.Mode() && receipt.text == other.text
}

func readInstallReceipt(root *os.Root, currentSHA string) (installReceipt, error) {
	file, info, err := openInstallFile(root, receiptName)
	if errors.Is(err, os.ErrNotExist) {
		return installReceipt{}, nil
	}
	if err != nil {
		return installReceipt{}, fmt.Errorf("unsafe Groot installation receipt: %w", err)
	}
	defer file.Close()
	contents, err := io.ReadAll(io.LimitReader(file, 66))
	if err != nil {
		return installReceipt{}, err
	}
	text := string(contents)
	recorded := strings.TrimSuffix(text, "\n")
	if recorded != currentSHA {
		build, _ := debug.ReadBuildInfo()
		if !checksumPattern.MatchString(recorded) || !installedByGo(build) {
			return installReceipt{}, fmt.Errorf("Groot installation receipt %s does not match the installed binary. Verify this installation before retrying", filepath.Join(root.Name(), receiptName))
		}
	}
	if err := verifyStagedInstall(root, file); err != nil {
		return installReceipt{}, err
	}
	return installReceipt{info: info, text: text}, nil
}

func stageInstallReceipt(root *os.Root, name, text string, mode os.FileMode) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(file, text)
	return errors.Join(err, file.Chmod(mode), file.Sync(), file.Close())
}

func publishInstall(ctx context.Context, root *os.Root, dir *os.File, name string, prior installReceipt) error {
	updateReceipt := name == "groot"
	var publishedReceipt os.FileInfo
	if updateReceipt {
		var err error
		publishedReceipt, err = root.Lstat(installLock + "/receipt")
		if err != nil {
			return err
		}
		if err := root.Rename(installLock+"/receipt", receiptName); err != nil {
			return fmt.Errorf("publish Groot installation receipt: %w", err)
		}
	}
	err := ctx.Err()
	if err == nil {
		err = root.Rename(installLock+"/download", name)
	}
	if err != nil {
		if updateReceipt {
			info, statErr := root.Lstat(receiptName)
			if statErr != nil || !os.SameFile(info, publishedReceipt) {
				err = errors.Join(err, errors.New("Groot installation receipt changed before rollback"))
			} else if prior.info != nil {
				err = errors.Join(err, root.Rename(installLock+"/previous", receiptName))
			} else {
				err = errors.Join(err, root.Remove(receiptName))
			}
		}
		return fmt.Errorf("replace Groot executable: %w", err)
	}
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("Groot executable was replaced, but the installation directory could not be synced: %w", err)
	}
	return nil
}

// Installing the public module over a curl binary replaces the executable
// but leaves the old receipt. Restrict this migration to the official module.
// The original executable and receipt are still checked again
// immediately before publishing, including their contents and ownership.
func installedByGo(info *debug.BuildInfo) bool {
	const module = "github.com/techsavvyash/groot"
	if info == nil || info.Path != module+"/cmd/groot" || info.Main.Path != module ||
		info.Main.Replace != nil || !semver.IsValid(info.Main.Version) {
		return false
	}
	value, ok := strings.CutPrefix(info.Main.Sum, "h1:")
	hash, err := base64.StdEncoding.DecodeString(value)
	return ok && err == nil && len(hash) == sha256.Size
}
