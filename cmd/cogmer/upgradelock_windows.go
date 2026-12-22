//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockStateUpgrade waits for, then holds, an exclusive lock on the file at path, and returns what
// releases it. Windows releases it too when the process ends.
func lockStateUpgrade(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	h := windows.Handle(f.Fd())
	var ol windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = windows.UnlockFileEx(h, 0, 1, 0, &ol)
		f.Close()
	}, nil
}
