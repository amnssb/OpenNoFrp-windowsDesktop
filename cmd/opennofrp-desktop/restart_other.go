//go:build !windows

package main

import "opennofrp-windowsdesktop/internal/platform"

func runRestartServiceCommand(_ []string) error {
	return platform.ErrUnsupportedPlatform
}

func triggerDetachedServiceRestart(_, _ string) error {
	return platform.ErrUnsupportedPlatform
}
