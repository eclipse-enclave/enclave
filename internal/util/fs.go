// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package util

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	return writeFileAtomic(path, data, mode, true)
}

// WriteFileAtomicNoSync is WriteFileAtomic without the fsync, for best-effort
// files written on a latency-sensitive path: a reader still never sees a
// partial file, but a crash may lose it.
func WriteFileAtomicNoSync(path string, data []byte, mode os.FileMode) error {
	return writeFileAtomic(path, data, mode, false)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode, sync bool) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	tmp, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if sync {
		if err := tmp.Sync(); err != nil {
			return err
		}
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil { // #nosec G703 -- path is supplied by trusted internal callers.
		return err
	}
	cleanup = false
	return nil
}

func SyncDir(path string) error {
	dir, err := os.Open(path) // #nosec G304 -- path is supplied by trusted internal callers.
	if err != nil {
		return err
	}
	defer func() {
		_ = dir.Close()
	}()

	if err := dir.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	return nil
}

// ErrSymlinkFile is what OpenRegularFile returns for a symlink it must not
// follow.
var ErrSymlinkFile = errors.New("file is a symlink")

// OpenRegularFile opens name through an os.Root on dir when it is a regular
// file. With followLinks, a symlink is followed while its relative target
// stays inside dir; without, a symlink at name is ErrSymlinkFile. The type is
// checked before the open, so a FIFO does not block it, and the opened file
// must be the one that was checked. The caller closes it.
func OpenRegularFile(dir string, name string, followLinks bool) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	stat := root.Lstat
	if followLinks {
		stat = root.Stat
	}
	info, err := stat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrSymlinkFile
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", name)
	}

	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	openedInfo, err := file.Stat()
	if err == nil && !os.SameFile(info, openedInfo) {
		err = fmt.Errorf("file changed while opening: %s", name)
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
