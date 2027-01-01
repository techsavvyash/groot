// Package filetree applies contained, preflighted changes to project files.
package filetree

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// File records a regular file's original contents and mode.
type File struct {
	Data []byte
	Mode os.FileMode
}

// CheckDirectory rejects symlinks and other non-directory ancestors.
func CheckDirectory(root *os.Root, name string) error {
	if !filepath.IsLocal(name) {
		return fmt.Errorf("unsafe directory %q", name)
	}
	for dir := filepath.Clean(name); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s must be a directory", dir)
		}
	}
	return nil
}

// Read rejects symlinks and special files. A zero mode denotes a missing file.
func Read(root *os.Root, name string) (File, error) {
	if !filepath.IsLocal(name) {
		return File{}, fmt.Errorf("unsafe file path %q", name)
	}
	if err := CheckDirectory(root, filepath.Dir(name)); err != nil {
		return File{}, err
	}
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return File{}, nil
	}
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() {
		return File{}, fmt.Errorf("%s must be a regular file", name)
	}
	data, err := root.ReadFile(name)
	return File{Data: data, Mode: info.Mode().Perm() | os.ModeType}, err
}

type Change struct {
	Path string
	Old  File
	New  File
}

// ExistingFile constructs a regular file image, with a marker even for mode 000.
func ExistingFile(data []byte, mode os.FileMode) File {
	return File{Data: data, Mode: mode.Perm() | os.ModeType}
}

func (file File) Exists() bool { return file.Mode != 0 }

func (file File) Equal(other File) bool {
	return file.Mode == other.Mode && bytes.Equal(file.Data, other.Data)
}

// Apply stages every replacement and rollback file before publishing any edits.
func Apply(root *os.Root, changes []Change) error {
	type staged struct {
		Change
		next, backup string
	}
	prepared := make([]staged, 0, len(changes))
	for _, change := range changes {
		old, err := Read(root, change.Path)
		if err != nil {
			return err
		}
		if !old.Equal(change.Old) {
			return fmt.Errorf("%s changed during planning", change.Path)
		}
		if !old.Equal(change.New) {
			prepared = append(prepared, staged{Change: change})
		}
	}
	if len(prepared) == 0 {
		return nil
	}
	workspace, err := NewStage(root, "write-")
	if err != nil {
		return err
	}
	defer workspace.Close()
	for index := range prepared {
		file := &prepared[index]
		dir := filepath.Dir(file.Path)
		if err := root.MkdirAll(dir, 0755); err != nil {
			return err
		}
		var err error
		file.next, err = stage(root, workspace.relative, file.New)
		if err != nil {
			return err
		}
		file.backup, err = stage(root, workspace.relative, file.Old)
		if err != nil {
			return err
		}
	}
	for _, file := range prepared {
		old, err := Read(root, file.Path)
		if err != nil {
			return err
		}
		if !old.Equal(file.Old) {
			return fmt.Errorf("%s changed during planning", file.Path)
		}
	}
	for index, file := range prepared {
		var err error
		if file.next != "" {
			err = publish(root, file.next, file.Path, file.New)
		} else {
			err = root.Remove(file.Path)
		}
		if err == nil {
			continue
		}
		for rollback := index - 1; rollback >= 0; rollback-- {
			old := prepared[rollback]
			if old.backup != "" {
				err = errors.Join(err, publish(root, old.backup, old.Path, old.Old))
			} else {
				err = errors.Join(err, root.Remove(old.Path))
			}
		}
		return err
	}
	return nil
}

// Rename within the project whenever possible. A separately mounted target
// (such as dist/) requires one atomic replacement on its own filesystem.
func publish(root *os.Root, from, to string, image File) error {
	if err := root.Rename(from, to); !errors.Is(err, syscall.EXDEV) {
		return err
	}
	local, err := stage(root, filepath.Dir(to), image)
	if err != nil {
		return err
	}
	defer root.Remove(local)
	return root.Rename(local, to)
}

func stage(root *os.Root, dir string, image File) (string, error) {
	if !image.Exists() {
		return "", nil
	}
	name := filepath.Join(dir, ".groot-stage-"+rand.Text())
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(image.Data)
	chmodErr := file.Chmod(image.Mode.Perm())
	if err := errors.Join(writeErr, chmodErr, file.Close()); err != nil {
		_ = root.Remove(name)
		return "", err
	}
	return name, nil
}
