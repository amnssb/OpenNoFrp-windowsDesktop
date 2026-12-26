//go:build !windows

package winsec

// ProtectString is a pass-through stub on non-Windows platforms.
func ProtectString(plain string) (string, error) {
	return plain, nil
}

// UnprotectString is a pass-through stub on non-Windows platforms.
func UnprotectString(val string) (string, error) {
	return val, nil
}
