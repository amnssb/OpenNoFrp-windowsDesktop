//go:build windows

package updater

import (
	"golang.org/x/sys/windows/registry"
)

func readWindowsProxyConfig() (enabled bool, proxyServer, proxyOverride string) {
	key, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return false, "", ""
	}
	defer key.Close()

	proxyEnable, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || proxyEnable != 1 {
		return false, "", ""
	}

	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil || server == "" {
		return false, "", ""
	}

	override, _, _ := key.GetStringValue("ProxyOverride")
	return true, server, override
}
