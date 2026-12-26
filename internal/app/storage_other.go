//go:build !windows

package app

import "opennofrp-windowsdesktop/internal/platform"

func getCustomDataDirPreference() string {
	return ""
}

// SetCustomDataDirPreference is only supported on Windows.
func SetCustomDataDirPreference(_ string) error {
	return platform.ErrUnsupportedPlatform
}
