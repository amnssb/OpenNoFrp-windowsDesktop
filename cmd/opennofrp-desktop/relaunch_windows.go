//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func waitForPIDExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)

	ms := uint32(0)
	if timeout > 0 {
		ms = uint32(timeout.Milliseconds())
	}
	_, _ = windows.WaitForSingleObject(h, ms)
}

func spawnDetachedRelaunch(exePath string, currentPID int) error {
	exe := strings.TrimSpace(exePath)
	if exe == "" {
		resolved, err := os.Executable()
		if err != nil {
			return err
		}
		exe = resolved
	}
	if eval, err := filepath.EvalSymlinks(exe); err == nil {
		exe = eval
	}

	var args []string
	if currentPID > 0 {
		args = append(args, "--wait-pid", strconv.Itoa(currentPID))
	}

	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch detached relaunch process: %w", err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}
