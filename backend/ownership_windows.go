//go:build windows

package main

import (
	"golang.org/x/sys/windows"
	"os"
)

func lockDatabaseFile(f *os.File) error {
	var overlapped windows.Overlapped
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
}
func multipleLinks(path string, _ os.FileInfo) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) != nil {
		return true
	}
	return info.NumberOfLinks > 1
}
func syncDirectory(path string) error { return nil } // Directory fsync is not portable on Windows.
