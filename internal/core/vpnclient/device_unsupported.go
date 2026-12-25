//go:build !windows || (!amd64 && !arm64 && !386)

package vpnclient

import (
	"fmt"

	"golang.zx2c4.com/wireguard/tun"
)

func openVPNDevice() (tun.Device, func(), error) {
	return nil, nil, fmt.Errorf("临时 VPN 桌面引擎目前支持 Windows AMD64/ARM64/x86")
}
