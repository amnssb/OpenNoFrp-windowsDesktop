//go:build !windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type otherServiceManager struct{}

// NewServiceManager returns a non-Windows ServiceManager implementation.
func NewServiceManager() ServiceManager {
	return &otherServiceManager{}
}

func (m *otherServiceManager) Status(name string) (ServiceStatus, error) {
	return ServiceStatus{
		Installed: false,
		Name:      normalizeServiceName(name),
		State:     ServiceStateNotInstalled,
		Elevated:  m.IsElevated(),
		Platform:  runtime.GOOS,
	}, nil
}

func (m *otherServiceManager) Install(_ ServiceInstallOptions) (bool, error) {
	return false, ErrUnsupportedPlatform
}

func (m *otherServiceManager) Uninstall(_ string) error {
	return ErrUnsupportedPlatform
}

func (m *otherServiceManager) Start(_ string) error {
	return ErrUnsupportedPlatform
}

func (m *otherServiceManager) Stop(_ string) error {
	return ErrUnsupportedPlatform
}

func (m *otherServiceManager) Restart(_ string) error {
	return ErrUnsupportedPlatform
}

func (m *otherServiceManager) IsElevated() bool {
	return os.Geteuid() == 0
}

func (m *otherServiceManager) RunElevated(_ string, _ []string) error {
	return ErrUnsupportedPlatform
}

func (m *otherServiceManager) GetAutoStart(_ string) (bool, error) {
	return false, nil
}

func (m *otherServiceManager) SetAutoStart(_, _, _ string, _ bool) error {
	return ErrUnsupportedPlatform
}

func (m *otherServiceManager) OpenFolder(path string) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errors.New("folder path cannot be empty")
	}
	cleaned = filepath.Clean(cleaned)
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", cleaned)
	} else {
		cmd = exec.Command("xdg-open", cleaned)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open folder %s: %w", cleaned, err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

func (m *otherServiceManager) OpenURL(rawURL string) error {
	validated, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", validated)
	} else {
		cmd = exec.Command("xdg-open", validated)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open URL %s: %w", validated, err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

// IsWindowsServiceProcess always returns false on non-Windows platforms.
func IsWindowsServiceProcess() bool {
	return false
}

// RunAsWindowsService is unsupported on non-Windows platforms.
func RunAsWindowsService(_ string, _ func(ctx context.Context, readyCh chan<- struct{}) error) error {
	return ErrUnsupportedPlatform
}
