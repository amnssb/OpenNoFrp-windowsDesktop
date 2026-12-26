//go:build !windows

package platform

// ShowNotification is a safe no-op on non-Windows platforms.
func (t *noopTray) ShowNotification(title, message string, isError bool) {}
