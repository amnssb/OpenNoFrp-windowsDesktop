//go:build !windows

package main

import "opennofrp-windowsdesktop/internal/app"

func runGUI(application *app.App) error {
	return runDevServer(application, "127.0.0.1:18492")
}
