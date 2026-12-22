package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var errOwnership = errors.New("database is in use or cannot be exclusively locked; stop the server first")

// Resolve both an existing database symlink and symlinks in its parent. All CLI
// modes use this exact canonical name before opening SQLite. Hard-linked database
// aliases are refused because no pathname-based lock can unify them reliably.
func acquireDatabase(path string) (string, func(), error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", nil, errOwnership
	}
	if err = os.MkdirAll(filepath.Dir(absolute), 0700); err != nil {
		return "", nil, errOwnership
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if os.IsNotExist(err) {
		parent, e := filepath.EvalSymlinks(filepath.Dir(absolute))
		if e != nil {
			return "", nil, errOwnership
		}
		canonical = filepath.Join(parent, filepath.Base(absolute))
	} else if err != nil {
		return "", nil, errOwnership
	}
	if st, e := os.Stat(canonical); e == nil {
		if !st.Mode().IsRegular() || multipleLinks(canonical, st) {
			return "", nil, errOwnership
		}
	} else if !os.IsNotExist(e) {
		return "", nil, errOwnership
	}
	if runtime.GOOS == "windows" {
		canonical = strings.ToLower(canonical)
	}
	lockPath := canonical + ".lock"
	if st, e := os.Lstat(lockPath); e == nil && !st.Mode().IsRegular() {
		return "", nil, errOwnership
	} else if e != nil && !os.IsNotExist(e) {
		return "", nil, errOwnership
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", nil, errOwnership
	}
	actual, e := f.Stat()
	named, e2 := os.Lstat(lockPath)
	if e != nil || e2 != nil || !os.SameFile(actual, named) || !named.Mode().IsRegular() {
		f.Close()
		return "", nil, errOwnership
	}
	if err = lockDatabaseFile(f); err != nil {
		f.Close()
		return "", nil, errOwnership
	}
	return canonical, func() { _ = f.Close() }, nil
}
