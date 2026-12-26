//go:build !windows

package updater

func readWindowsProxyConfig() (enabled bool, proxyServer, proxyOverride string) {
	return false, "", ""
}
