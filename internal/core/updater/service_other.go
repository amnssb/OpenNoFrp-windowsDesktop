//go:build !windows

package updater

import "context"

func maybeRestartInstalledService(_ context.Context, _, _ string) (bool, error) {
	return false, nil
}
