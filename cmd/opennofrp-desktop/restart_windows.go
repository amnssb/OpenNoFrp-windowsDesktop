//go:build windows

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"opennofrp-windowsdesktop/internal/core/updater"
	"opennofrp-windowsdesktop/internal/platform"
)

func runRestartServiceCommand(args []string) error {
	fs := flag.NewFlagSet("_restart-service", flag.ContinueOnError)
	serviceName := fs.String("name", platform.DefaultServiceName, "Windows SCM service name")
	execPath := fs.String("exe", "", "Target executable path for rollback verification")
	logPath := fs.String("log", "", "Optional log file path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logf := func(format string, a ...any) {
		line := fmt.Sprintf("[%s] %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, a...))
		if p := strings.TrimSpace(*logPath); p != "" {
			_ = os.MkdirAll(filepath.Dir(p), 0o700)
			if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				_, _ = f.WriteString(line)
				_ = f.Close()
			}
		}
		fmt.Fprint(os.Stderr, line)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	logf("starting detached Windows SCM restart and 6s health verification for %s", *serviceName)
	if err := updater.RestartWindowsService(ctx, *serviceName, strings.TrimSpace(*execPath)); err != nil {
		logf("service restart failed (rollback attempted): %v", err)
		return err
	}
	logf("service %s restarted and passed 6s PID stability check", *serviceName)
	return nil
}

func triggerDetachedServiceRestart(serviceName, stateDir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if eval, err := filepath.EvalSymlinks(exe); err == nil {
		exe = eval
	}
	svcName := strings.TrimSpace(serviceName)
	if svcName == "" {
		svcName = platform.DefaultServiceName
	}

	args := []string{"_restart-service", "-name", svcName, "-exe", exe}
	if strings.TrimSpace(stateDir) != "" {
		args = append(args, "-log", filepath.Join(stateDir, "logs", "update-restart.log"))
	}

	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch detached service restart helper: %w", err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}
