package project

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/techsavvyash/groot/internal/filetree"
)

const stagedIdentity = ".groot/staged-project-name"

// PreserveLegacyIdentity records the inferred name for subprocesses that read
// a private staged copy of a legacy Go project. The hint is never a manifest.
func PreserveLegacyIdentity(stage *os.Root, manifest Manifest) error {
	if !manifest.Legacy || manifest.Language != "go" {
		return nil
	}
	private, err := privateStage(stage.Name())
	if err != nil {
		return err
	}
	if !private || !validLegacyIdentity(manifest.Name) {
		return errors.New("cannot preserve legacy identity outside a private Groot stage")
	}
	if _, err := stage.Lstat("groot.yaml"); err == nil {
		return errors.New("cannot preserve legacy identity alongside a staged groot.yaml")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := filetree.CheckDirectory(stage, ".groot"); err != nil {
		return err
	}
	if err := stage.MkdirAll(".groot", 0700); err != nil {
		return err
	}
	file, err := stage.OpenFile(stagedIdentity, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(manifest.Name)
	return errors.Join(writeErr, file.Close())
}

// RemoveVerifiedLegacyIdentity checks that a staged generator left the name
// and legacy format intact, then removes the hint before publication.
func RemoveVerifiedLegacyIdentity(dir string, manifest Manifest) error {
	if !manifest.Legacy || manifest.Language != "go" {
		return nil
	}
	private, err := privateStage(dir)
	if err != nil {
		return err
	}
	if !private {
		return errors.New("cannot remove legacy identity outside a private Groot stage")
	}
	current, err := Load(dir)
	if err != nil || current != manifest {
		return errors.New("staged legacy project identity changed")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(stagedIdentity)
}

// IsStagedLegacyIdentity identifies the hint during nested staging. The same
// file may be listed with different directory casing on some filesystems.
func IsStagedLegacyIdentity(root *os.Root, path string) bool {
	if !strings.EqualFold(filepath.ToSlash(path), stagedIdentity) {
		return false
	}
	private, err := privateStage(root.Name())
	if err != nil || !private {
		return false
	}
	canonical, err := root.Lstat(stagedIdentity)
	if err != nil || !canonical.Mode().IsRegular() {
		return false
	}
	entry, err := root.Lstat(path)
	return err == nil && os.SameFile(canonical, entry)
}

func stagedLegacyName(dir string) (string, error) {
	private, err := privateStage(dir)
	if err != nil || !private {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	hint, err := filetree.Read(root, stagedIdentity)
	if err != nil || !hint.Exists() {
		return "", err
	}
	name := string(hint.Data)
	if hint.Mode.Perm() != 0600 || !validLegacyIdentity(name) {
		return "", errors.New("invalid staged legacy project identity")
	}
	return name, nil
}

func privateStage(dir string) (bool, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	name := filepath.Base(absolute)
	suffix, matched := strings.CutPrefix(name, ".groot-plan-")
	if !matched {
		suffix, matched = strings.CutPrefix(name, ".groot-stage-")
	}
	if !matched || suffix == "" || strings.Trim(suffix, "0123456789") != "" {
		return false, nil
	}
	info, err := os.Lstat(absolute)
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0, err
}

func validLegacyIdentity(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !strings.ContainsRune(name, 0)
}
