// Package sysproxy resolves local proxy endpoints from sing-box configs and
// manages OS-level system proxy settings across Linux, macOS, and Windows.
package sysproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// Endpoint represents a local proxy listener exposed by sing-box.
type Endpoint struct {
	Host string
	Port int
	Type string // "mixed", "http", or "socks"
}

// Address returns host:port formatted for IPv4 or IPv6.
func (e Endpoint) Address() string {
	if e.Host == "" || e.Port <= 0 {
		return ""
	}
	return net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
}

type rawInbound struct {
	Type       string `json:"type"`
	Listen     string `json:"listen"`
	ListenPort int    `json:"listen_port"`
}

type rawConfig struct {
	Inbounds []rawInbound `json:"inbounds"`
}

// ParseInboundProxyFile reads a sing-box JSON config file and resolves the
// preferred local proxy endpoint.
func ParseInboundProxyFile(path string) (Endpoint, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Endpoint{}, fmt.Errorf("读取配置文件失败: %w", err)
	}
	return ParseInboundProxy(data)
}

// ParseInboundProxy inspects sing-box `inbounds` in priority order:
// mixed > http > socks. Wildcard listen addresses normalize to 127.0.0.1.
func ParseInboundProxy(configJSON []byte) (Endpoint, error) {
	var cfg rawConfig
	if err := json.Unmarshal(configJSON, &cfg); err != nil {
		return Endpoint{}, fmt.Errorf("解析配置 JSON 失败: %w", err)
	}

	var best Endpoint
	bestRank := 0
	for _, in := range cfg.Inbounds {
		if in.ListenPort < 1 || in.ListenPort > 65535 {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(in.Type))
		var rank int
		switch typ {
		case "mixed":
			rank = 3
		case "http":
			rank = 2
		case "socks":
			rank = 1
		default:
			continue
		}
		if rank > bestRank {
			bestRank = rank
			best = Endpoint{
				Host: normalizeListenHost(in.Listen),
				Port: in.ListenPort,
				Type: typ,
			}
		}
	}

	if bestRank == 0 {
		return Endpoint{}, errors.New("当前配置中未找到有效的 mixed/http/socks 入站端口，请在设置中手动指定系统代理地址")
	}
	return best, nil
}

func normalizeListenHost(listen string) string {
	h := strings.TrimSpace(listen)
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	switch h {
	case "", "0.0.0.0", "::", "::0":
		return "127.0.0.1"
	default:
		return h
	}
}
