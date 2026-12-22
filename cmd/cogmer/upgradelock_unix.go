//go:build !windows

package main

import (
	"os"
	"syscall"
)

// lockStateUpgrade waits for, then holds, an exclusive lock on the file at path, and returns what
// releases it. The operating system releases it too when the process ends, so a program that dies
// during an upgrade leaves no lock behind. Apart from dataversion.go because Windows locks a file
// with another call.
func lockStateUpgrade(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
