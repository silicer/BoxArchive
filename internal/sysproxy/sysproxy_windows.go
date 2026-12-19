//go:build windows

package sysproxy

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

const (
	internetSettingsKey       = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	internetOptionSettingsChg = 39
	internetOptionRefresh     = 37
	defaultBypass             = `localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>`
)

var (
	wininet            = syscall.NewLazyDLL("wininet.dll")
	procInternetSetOpt = wininet.NewProc("InternetSetOptionW")
)

func applySystemProxy(enable bool, ep Endpoint) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, internetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开 Windows 代理注册表失败: %w", err)
	}
	defer key.Close()

	if !enable {
		if err := key.SetDWordValue("ProxyEnable", 0); err != nil {
			return fmt.Errorf("关闭系统代理注册表失败: %w", err)
		}
		refreshWinInet()
		return nil
	}

	server := ep.Address()
	if ep.Type == "socks" {
		server = "socks=" + server
	}
	if err := key.SetStringValue("ProxyServer", server); err != nil {
		return fmt.Errorf("写入 ProxyServer 失败: %w", err)
	}
	if err := key.SetStringValue("ProxyOverride", defaultBypass); err != nil {
		return fmt.Errorf("写入 ProxyOverride 失败: %w", err)
	}
	if err := key.SetDWordValue("ProxyEnable", 1); err != nil {
		return fmt.Errorf("启用 ProxyEnable 失败: %w", err)
	}
	refreshWinInet()
	return nil
}

func refreshWinInet() {
	_, _, _ = procInternetSetOpt.Call(0, internetOptionSettingsChg, 0, 0)
	_, _, _ = procInternetSetOpt.Call(0, internetOptionRefresh, 0, 0)
}
