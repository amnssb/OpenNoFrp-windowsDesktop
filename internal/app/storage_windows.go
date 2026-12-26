//go:build windows

package app

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const customDataDirRegKey = `Software\OpenNoFrpDesktop`
const customDataDirRegValue = "DataDir"

func getCustomDataDirPreference() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, customDataDirRegKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()

	val, _, err := k.GetStringValue(customDataDirRegValue)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

// SetCustomDataDirPreference persists or clears the user's custom data directory
// pointer under HKCU\Software\OpenNoFrpDesktop\DataDir.
func SetCustomDataDirPreference(dir string) error {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		k, err := registry.OpenKey(registry.CURRENT_USER, customDataDirRegKey, registry.SET_VALUE)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return err
		}
		defer k.Close()
		err = k.DeleteValue(customDataDirRegValue)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, customDataDirRegKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(customDataDirRegValue, trimmed)
}
