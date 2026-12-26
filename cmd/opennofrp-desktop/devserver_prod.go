//go:build !dev

package main

import (
	"errors"

	"opennofrp-windowsdesktop/internal/app"
)

func runDevServerCommand(_ []string) error {
	return errors.New("dev-server is disabled in production builds (rebuild with -tags dev to enable)")
}

func runDevServer(_ *app.App, _ string) error {
	return errors.New("dev-server is disabled in production builds (rebuild with -tags dev to enable)")
}
