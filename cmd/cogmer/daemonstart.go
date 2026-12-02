package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// startDaemon starts a daemon of this binary that outlives the process that started it, with its
// output appended to the daemon's log, detached and logged as the plugin's shell function starts
// one (D-150). A command in a cloud task starts the task's daemon this way (D-388).
func startDaemon() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := ensureStateDir(); err != nil {
		return err
	}
	logFile, err := os.OpenFile(filepath.Join(homeDir(), "daemon.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	markDaemonStarting()
	cmd := exec.Command(exe, "daemon")
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = logFile, logFile
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Fprintf(logFile, "%s command: starting %s on %s (pid %d)\n", time.Now().UTC().Format(time.RFC3339), exe, addr(), cmd.Process.Pid)
	return cmd.Process.Release()
}
