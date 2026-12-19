//go:build linux

package sysproxy

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func applySystemProxy(enable bool, ep Endpoint) error {
	desktop := strings.ToLower(strings.TrimSpace(os.Getenv("XDG_CURRENT_DESKTOP") + " " + os.Getenv("DESKTOP_SESSION")))

	isKDE := strings.Contains(desktop, "kde") || strings.Contains(desktop, "plasma")
	isGNOME := strings.Contains(desktop, "gnome") ||
		strings.Contains(desktop, "ubuntu") ||
		strings.Contains(desktop, "cinnamon") ||
		strings.Contains(desktop, "mate") ||
		strings.Contains(desktop, "budgie")

	if isKDE {
		if kwrite, ok := findKWriteConfig(); ok {
			return applyKDEProxy(kwrite, enable, ep)
		}
	}
	if isGNOME || !isKDE {
		if gsettings, err := exec.LookPath("gsettings"); err == nil {
			if err := applyGNOMEProxy(gsettings, enable, ep); err == nil {
				return nil
			} else if isGNOME {
				return err
			}
		}
	}
	if kwrite, ok := findKWriteConfig(); ok {
		return applyKDEProxy(kwrite, enable, ep)
	}

	if !enable {
		return nil
	}
	deName := strings.TrimSpace(os.Getenv("XDG_CURRENT_DESKTOP"))
	if deName == "" {
		deName = "未知桌面环境"
	}
	return fmt.Errorf("当前桌面环境（%s）未检测到 gsettings 或 kwriteconfig，无法自动设置系统代理；请手动将代理设为 %s", deName, ep.Address())
}

func applyGNOMEProxy(gsettings string, enable bool, ep Endpoint) error {
	if !enable {
		return runCmd(gsettings, "set", "org.gnome.system.proxy", "mode", "none")
	}

	portStr := strconv.Itoa(ep.Port)
	cmds := [][]string{
		{"set", "org.gnome.system.proxy", "mode", "manual"},
		{"set", "org.gnome.system.proxy", "ignore-hosts", "['localhost', '127.0.0.0/8', '::1']"},
	}
	if ep.Type == "socks" {
		cmds = append(cmds,
			[]string{"set", "org.gnome.system.proxy.socks", "host", ep.Host},
			[]string{"set", "org.gnome.system.proxy.socks", "port", portStr},
		)
	} else {
		cmds = append(cmds,
			[]string{"set", "org.gnome.system.proxy.http", "host", ep.Host},
			[]string{"set", "org.gnome.system.proxy.http", "port", portStr},
			[]string{"set", "org.gnome.system.proxy.https", "host", ep.Host},
			[]string{"set", "org.gnome.system.proxy.https", "port", portStr},
		)
		if ep.Type == "mixed" {
			cmds = append(cmds,
				[]string{"set", "org.gnome.system.proxy.socks", "host", ep.Host},
				[]string{"set", "org.gnome.system.proxy.socks", "port", portStr},
			)
		}
	}

	for _, args := range cmds {
		if err := runCmd(gsettings, args...); err != nil {
			return fmt.Errorf("gsettings 设置系统代理失败: %w", err)
		}
	}
	return nil
}

func findKWriteConfig() (string, bool) {
	for _, name := range []string{"kwriteconfig6", "kwriteconfig5"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, true
		}
	}
	return "", false
}

func applyKDEProxy(kwrite string, enable bool, ep Endpoint) error {
	var cmds [][]string
	if !enable {
		cmds = [][]string{
			{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "0"},
		}
	} else {
		addr := ep.Address()
		httpURL := "http://" + addr
		socksURL := "socks://" + addr
		cmds = [][]string{
			{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "ProxyType", "1"},
			{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "NoProxyFor", "localhost,127.0.0.1,::1"},
		}
		if ep.Type == "socks" {
			cmds = append(cmds,
				[]string{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "socksProxy", socksURL},
			)
		} else {
			cmds = append(cmds,
				[]string{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpProxy", httpURL},
				[]string{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "httpsProxy", httpURL},
			)
			if ep.Type == "mixed" {
				cmds = append(cmds,
					[]string{"--file", "kioslaverc", "--group", "Proxy Settings", "--key", "socksProxy", socksURL},
				)
			}
		}
	}

	for _, args := range cmds {
		if err := runCmd(kwrite, args...); err != nil {
			return fmt.Errorf("KDE 代理设置失败: %w", err)
		}
	}
	if dbus, err := exec.LookPath("dbus-send"); err == nil {
		_ = runCmd(dbus, "--type=signal", "/KIO/Scheduler", "org.kde.KIO.Scheduler.reparseSlaveConfiguration", "string:")
	}
	return nil
}

func runCmd(bin string, args ...string) error {
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}
