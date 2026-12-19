//go:build darwin

package sysproxy

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

func applySystemProxy(enable bool, ep Endpoint) error {
	services, err := listNetworkServices()
	if err != nil {
		return err
	}
	if len(services) == 0 {
		return fmt.Errorf("未找到可用的 macOS 网络服务")
	}

	portStr := strconv.Itoa(ep.Port)
	for _, svc := range services {
		if !enable {
			_ = runNetworkSetup("-setwebproxystate", svc, "off")
			_ = runNetworkSetup("-setsecurewebproxystate", svc, "off")
			_ = runNetworkSetup("-setsocksfirewallproxystate", svc, "off")
			continue
		}

		_ = runNetworkSetup("-setproxybypassdomains", svc, "localhost", "127.0.0.1", "::1", "*.local")
		if ep.Type == "socks" {
			if err := runNetworkSetup("-setsocksfirewallproxy", svc, ep.Host, portStr); err != nil {
				return err
			}
			_ = runNetworkSetup("-setwebproxystate", svc, "off")
			_ = runNetworkSetup("-setsecurewebproxystate", svc, "off")
		} else {
			if err := runNetworkSetup("-setwebproxy", svc, ep.Host, portStr); err != nil {
				return err
			}
			if err := runNetworkSetup("-setsecurewebproxy", svc, ep.Host, portStr); err != nil {
				return err
			}
			if ep.Type == "mixed" {
				if err := runNetworkSetup("-setsocksfirewallproxy", svc, ep.Host, portStr); err != nil {
					return err
				}
			} else {
				_ = runNetworkSetup("-setsocksfirewallproxystate", svc, "off")
			}
		}
	}
	return nil
}

func listNetworkServices() ([]string, error) {
	out, err := exec.Command("networksetup", "-listallnetworkservices").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("列出网络服务失败: %w", err)
	}
	lines := strings.Split(string(out), "\n")
	var services []string
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if i == 0 || line == "" || strings.HasPrefix(line, "*") {
			continue
		}
		services = append(services, line)
	}
	return services, nil
}

func runNetworkSetup(args ...string) error {
	out, err := exec.Command("networksetup", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("networksetup %s 失败: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
