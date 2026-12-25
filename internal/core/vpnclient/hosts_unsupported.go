//go:build !windows

package vpnclient

import (
	"fmt"
	"os"
)

func systemHostsPath() string               { return "/etc/hosts" }
func lockHostsFile(*os.File) (func(), error) { return nil, fmt.Errorf("此系统暂不支持 HOST 配置") }
func flushDNSCache()                        {}
