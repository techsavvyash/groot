package filetree

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const TempPath = ".groot/tmp"

// Stage is a private directory for one command. A project stage owns its own
// handle because a dev revision may outlive the caller's open project.
type Stage struct {
	Dir      string
	root     *os.Root
	relative string
	parents  []string
}

func (s *Stage) Close() {
	if s.root == nil {
		// A sibling stage for checkout-relative dependencies.
		if s.Dir != "" {
			_ = os.RemoveAll(s.Dir)
		}
		return
	}
	if s.relative != "" {
		_ = s.root.RemoveAll(s.relative)
	}
	for i := len(s.parents) - 1; i >= 0; i-- {
		// Remove only directories we created and only while still empty.
		_ = s.root.Remove(s.parents[i])
	}
	_ = s.root.Close()
}

func NewStage(root *os.Root, prefix string) (*Stage, error) {
	if strings.ContainsAny(prefix, `/\`) {
		return nil, errors.New("invalid stage prefix")
	}
	absolute, err := filepath.Abs(root.Name())
	if err != nil {
		return nil, err
	}
	// Another command can finish and remove its empty staging directory
	// between two mkdir calls. Retry only that case.
	for attempt := 0; ; attempt++ {
		s, err := createStage(root, absolute, prefix)
		if attempt == 3 || !errors.Is(err, os.ErrNotExist) {
			return s, err
		}
	}
}

func createStage(root *os.Root, absolute, prefix string) (*Stage, error) {
	handle, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	const staging = TempPath + "/staging"
	s := &Stage{root: handle}
	for _, name := range []string{".groot", TempPath, staging} {
		if err := handle.Mkdir(name, 0700); err == nil {
			s.parents = append(s.parents, name)
		} else if !errors.Is(err, os.ErrExist) {
			s.Close()
			return nil, err
		} else if err := CheckDirectory(handle, name); err != nil {
			s.Close()
			return nil, fmt.Errorf("unsafe Groot staging path: %w", err)
		}
	}
	// Keep the numeric suffix recognized by legacy staged projects.
	var nonce [8]byte
	rand.Read(nonce[:])
	relative := filepath.Join(staging, prefix+strconv.FormatUint(binary.LittleEndian.Uint64(nonce[:]), 10))
	if err := handle.Mkdir(relative, 0700); err != nil {
		s.Close()
		return nil, err
	}
	s.relative = relative
	s.Dir = filepath.Join(absolute, relative)
	return s, nil
}
