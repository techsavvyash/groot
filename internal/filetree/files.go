// Package filetree applies contained, preflighted changes to project files.
package filetree

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	defer func() {
		for _, file := range prepared {
			if file.next != "" {
				_ = root.Remove(file.next)
			}
			if file.backup != "" {
				_ = root.Remove(file.backup)
			}
		}
	}()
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
	for index := range prepared {
		file := &prepared[index]
		dir := filepath.Dir(file.Path)
		if err := root.MkdirAll(dir, 0755); err != nil {
			return err
		}
		var err error
		file.next, err = stage(root, dir, file.New)
		if err != nil {
			return err
		}
		file.backup, err = stage(root, dir, file.Old)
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
			err = root.Rename(file.next, file.Path)
		} else {
			err = root.Remove(file.Path)
		}
		if err == nil {
			continue
		}
		for rollback := index - 1; rollback >= 0; rollback-- {
			old := prepared[rollback]
			if old.backup != "" {
				err = errors.Join(err, root.Rename(old.backup, old.Path))
			} else {
				err = errors.Join(err, root.Remove(old.Path))
			}
		}
		return err
	}
	return nil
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
