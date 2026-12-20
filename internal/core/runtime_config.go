package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"

	"boxarchive/internal/config"
)

// ControlMode identifies which sing-box runtime control API is used.
type ControlMode string

const (
	ControlModeNone       ControlMode = ""
	ControlModeSingBoxAPI ControlMode = "singbox_api"
	ControlModeClashAPI   ControlMode = "clash_api"
)

// ControlEndpoint describes the resolved local control API endpoint.
type ControlEndpoint struct {
	Mode     ControlMode
	Addr     string // normalized host:port for loopback client requests
	Secret   string
	Injected bool
}

var singBoxSemverRe = regexp.MustCompile(`(?i)\bv?(\d+)\.(\d+)\.(\d+)`)

// ParseSingBoxSemver extracts the semantic version from `sing-box version` output.
func ParseSingBoxSemver(versionLine string) (major, minor, patch int, ok bool) {
	m := singBoxSemverRe.FindStringSubmatch(strings.TrimSpace(versionLine))
	if len(m) != 4 {
		return 0, 0, 0, false
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return maj, min, pat, true
}

// SupportsNativeAPI reports whether versionLine is sing-box >= 1.14.0, which
// exposes the native gRPC-Web API under services[type="api"].
func SupportsNativeAPI(versionLine string) bool {
	maj, min, _, ok := ParseSingBoxSemver(versionLine)
	if !ok {
		return false
	}
	return maj > 1 || (maj == 1 && min >= 14)
}

// RuntimeOptions configures runtime-only overrides applied after preprocessing
// and before control API injection.
type RuntimeOptions struct {
	OverrideMixedPort bool
	MixedListenPort   int
	MixedAllowLAN     bool
}

// PrepareRuntimeConfig reads profilePath without modifying it, ensures
// experimental.cache_file is enabled if absent, reuses or injects a local
// control API (sing-box 1.14+ native API or Clash API fallback), and writes
// the resulting runtime config atomically to runtimePath.
func PrepareRuntimeConfig(profilePath, runtimePath, versionLine string) (ControlEndpoint, error) {
	return PrepareRuntimeConfigWithOptions(profilePath, runtimePath, versionLine, RuntimeOptions{})
}

// PrepareRuntimeConfigWithOptions applies optional mixed inbound overrides,
// ensures experimental.cache_file is enabled if absent, reuses or injects a
// local control API, and writes the resulting config atomically to runtimePath.
func PrepareRuntimeConfigWithOptions(profilePath, runtimePath, versionLine string, opts RuntimeOptions) (ControlEndpoint, error) {
	data, err := os.ReadFile(profilePath)
	if err != nil {
		return ControlEndpoint{}, fmt.Errorf("读取订阅配置失败: %w", err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return ControlEndpoint{}, fmt.Errorf("解析订阅配置 JSON 失败: %w", err)
	}
	if root == nil {
		return ControlEndpoint{}, errors.New("订阅配置根节点不是有效的 JSON 对象")
	}

	if opts.OverrideMixedPort {
		if err := applyMixedInboundOverride(root, opts.MixedListenPort, opts.MixedAllowLAN); err != nil {
			return ControlEndpoint{}, err
		}
	}

	exp := ensureObjectField(root, "experimental")
	if _, exists := exp["cache_file"]; !exists {
		exp["cache_file"] = map[string]any{
			"enabled": true,
			"path":    "cache.db",
		}
	}

	var ep ControlEndpoint
	if SupportsNativeAPI(versionLine) {
		ep, err = ensureNativeAPIService(root)
	} else {
		ep, err = ensureClashAPI(exp)
	}
	if err != nil {
		return ControlEndpoint{}, err
	}

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return ControlEndpoint{}, fmt.Errorf("序列化运行时配置失败: %w", err)
	}
	out = append(out, '\n')
	if err := config.AtomicWriteFile(runtimePath, out, 0o600); err != nil {
		return ControlEndpoint{}, fmt.Errorf("写入运行时配置失败: %w", err)
	}
	return ep, nil
}

func ensureObjectField(parent map[string]any, key string) map[string]any {
	if raw, ok := parent[key]; ok {
		if m, ok := raw.(map[string]any); ok && m != nil {
			return m
		}
	}
	m := make(map[string]any)
	parent[key] = m
	return m
}

func applyMixedInboundOverride(root map[string]any, port int, allowLAN bool) error {
	if port < 1 || port > 65535 {
		return errors.New("监听端口覆写端口必须在 1 到 65535 之间")
	}
	listen := "127.0.0.1"
	if allowLAN {
		listen = "0.0.0.0"
	}

	var inbounds []any
	if raw, ok := root["inbounds"]; ok {
		if list, ok := raw.([]any); ok {
			inbounds = list
		}
	}

	usedTags := make(map[string]struct{}, len(inbounds))
	for _, entry := range inbounds {
		obj, ok := entry.(map[string]any)
		if !ok || obj == nil {
			continue
		}
		if tag, ok := obj["tag"].(string); ok && strings.TrimSpace(tag) != "" {
			usedTags[strings.TrimSpace(tag)] = struct{}{}
		}
		typ, _ := obj["type"].(string)
		if strings.EqualFold(strings.TrimSpace(typ), "mixed") {
			obj["listen"] = listen
			obj["listen_port"] = port
			return nil
		}
	}

	tag := uniqueTag("boxarchive-mixed-in", usedTags)
	inbounds = append(inbounds, map[string]any{
		"type":        "mixed",
		"tag":         tag,
		"listen":      listen,
		"listen_port": port,
	})
	root["inbounds"] = inbounds
	return nil
}

func ensureNativeAPIService(root map[string]any) (ControlEndpoint, error) {
	var services []any
	if raw, ok := root["services"]; ok {
		if list, ok := raw.([]any); ok {
			services = list
		}
	}

	usedTags := make(map[string]struct{}, len(services))
	for _, entry := range services {
		obj, ok := entry.(map[string]any)
		if !ok || obj == nil {
			continue
		}
		if tag, ok := obj["tag"].(string); ok && strings.TrimSpace(tag) != "" {
			usedTags[strings.TrimSpace(tag)] = struct{}{}
		}
		typ, _ := obj["type"].(string)
		if !strings.EqualFold(strings.TrimSpace(typ), "api") {
			continue
		}
		if hasTLSEnabled(obj) {
			continue
		}
		port := jsonInt(obj["listen_port"])
		if port < 1 || port > 65535 {
			continue
		}
		listen, _ := obj["listen"].(string)
		secret, _ := obj["secret"].(string)
		return ControlEndpoint{
			Mode:     ControlModeSingBoxAPI,
			Addr:     net.JoinHostPort(normalizeControlHost(listen), strconv.Itoa(port)),
			Secret:   secret,
			Injected: false,
		}, nil
	}

	port, err := pickFreeLoopbackPort()
	if err != nil {
		return ControlEndpoint{}, err
	}
	secret, err := randomControlSecret()
	if err != nil {
		return ControlEndpoint{}, err
	}
	tag := uniqueTag("boxarchive-api", usedTags)
	services = append(services, map[string]any{
		"type":        "api",
		"tag":         tag,
		"listen":      "127.0.0.1",
		"listen_port": port,
		"secret":      secret,
	})
	root["services"] = services
	return ControlEndpoint{
		Mode:     ControlModeSingBoxAPI,
		Addr:     net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		Secret:   secret,
		Injected: true,
	}, nil
}

func ensureClashAPI(exp map[string]any) (ControlEndpoint, error) {
	clash := ensureObjectField(exp, "clash_api")
	if rawCtrl, ok := clash["external_controller"].(string); ok {
		if addr, ok := normalizeControllerAddr(rawCtrl); ok {
			secret, _ := clash["secret"].(string)
			return ControlEndpoint{
				Mode:     ControlModeClashAPI,
				Addr:     addr,
				Secret:   secret,
				Injected: false,
			}, nil
		}
	}

	port, err := pickFreeLoopbackPort()
	if err != nil {
		return ControlEndpoint{}, err
	}
	secret, err := randomControlSecret()
	if err != nil {
		return ControlEndpoint{}, err
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	clash["external_controller"] = addr
	clash["secret"] = secret
	return ControlEndpoint{
		Mode:     ControlModeClashAPI,
		Addr:     addr,
		Secret:   secret,
		Injected: true,
	}, nil
}

func hasTLSEnabled(obj map[string]any) bool {
	tlsObj, ok := obj["tls"].(map[string]any)
	if !ok || tlsObj == nil {
		return false
	}
	enabled, ok := tlsObj["enabled"].(bool)
	return ok && enabled
}

func jsonInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0
		}
		return int(i)
	default:
		return 0
	}
}

func normalizeControllerAddr(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", false
	}
	port, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || port < 1 || port > 65535 {
		return "", false
	}
	return net.JoinHostPort(normalizeControlHost(host), strconv.Itoa(port)), true
}

func normalizeControlHost(listen string) string {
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

func uniqueTag(base string, used map[string]struct{}) string {
	if _, exists := used[base]; !exists {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if _, exists := used[cand]; !exists {
			return cand
		}
	}
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("分配本地控制端口失败: %w", err)
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, errors.New("无法解析分配的本地控制端口")
	}
	return addr.Port, nil
}

func randomControlSecret() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("生成控制密钥失败: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// ParseOfflineProxyGroups reads selector and urltest groups from a subscription
// JSON file so the Proxies tab can show a read-only preview while stopped.
func ParseOfflineProxyGroups(profilePath string) ([]ProxyGroup, error) {
	data, err := os.ReadFile(profilePath)
	if err != nil {
		return nil, fmt.Errorf("读取订阅配置失败: %w", err)
	}
	var cfg struct {
		Outbounds []struct {
			Tag       string   `json:"tag"`
			Type      string   `json:"type"`
			Default   string   `json:"default"`
			Outbounds []string `json:"outbounds"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析订阅出站失败: %w", err)
	}

	typesByTag := make(map[string]string, len(cfg.Outbounds))
	for _, out := range cfg.Outbounds {
		tag := strings.TrimSpace(out.Tag)
		if tag != "" {
			typesByTag[tag] = strings.ToLower(strings.TrimSpace(out.Type))
		}
	}

	groups := make([]ProxyGroup, 0)
	for _, out := range cfg.Outbounds {
		typ := strings.ToLower(strings.TrimSpace(out.Type))
		if typ != "selector" && typ != "urltest" {
			continue
		}
		tag := strings.TrimSpace(out.Tag)
		if tag == "" {
			continue
		}
		items := make([]ProxyItem, 0, len(out.Outbounds))
		for _, member := range out.Outbounds {
			mTag := strings.TrimSpace(member)
			if mTag == "" {
				continue
			}
			items = append(items, ProxyItem{
				Tag:  mTag,
				Type: typesByTag[mTag],
			})
		}
		selected := strings.TrimSpace(out.Default)
		if selected == "" && len(items) > 0 {
			selected = items[0].Tag
		}
		groups = append(groups, ProxyGroup{
			Tag:        tag,
			Type:       typ,
			Selectable: typ == "selector",
			Selected:   selected,
			Items:      items,
		})
	}
	return groups, nil
}
