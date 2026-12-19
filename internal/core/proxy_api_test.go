package core

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseSingBoxSemverAndSupportsNativeAPI(t *testing.T) {
	cases := []struct {
		line      string
		ok        bool
		maj, min  int
		nativeAPI bool
	}{
		{"sing-box version 1.14.0", true, 1, 14, true},
		{"sing-box version 1.14.0-alpha.3", true, 1, 14, true},
		{"sing-box version v1.15.2", true, 1, 15, true},
		{"sing-box version 1.13.9", true, 1, 13, false},
		{"sing-box version 1.12.0", true, 1, 12, false},
		{"unknown output", false, 0, 0, false},
	}
	for _, tc := range cases {
		maj, min, _, ok := ParseSingBoxSemver(tc.line)
		if ok != tc.ok || maj != tc.maj || min != tc.min {
			t.Fatalf("ParseSingBoxSemver(%q) = (%d,%d,ok=%v), want (%d,%d,ok=%v)", tc.line, maj, min, ok, tc.maj, tc.min, tc.ok)
		}
		if got := SupportsNativeAPI(tc.line); got != tc.nativeAPI {
			t.Fatalf("SupportsNativeAPI(%q) = %v, want %v", tc.line, got, tc.nativeAPI)
		}
	}
}

func TestPrepareRuntimeConfigAllCases(t *testing.T) {
	dir := t.TempDir()

	writeProfile := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	readJSON := func(p string) map[string]any {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	t.Run("1.14+ injects native api and cache_file without touching profile", func(t *testing.T) {
		orig := `{"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":7890}],"outbounds":[{"type":"direct","tag":"direct"}]}`
		prof := writeProfile("p1.json", orig)
		rt := filepath.Join(dir, "rt1.json")

		ep, err := PrepareRuntimeConfig(prof, rt, "sing-box version 1.14.0")
		if err != nil {
			t.Fatalf("PrepareRuntimeConfig: %v", err)
		}
		if ep.Mode != ControlModeSingBoxAPI || !ep.Injected || !strings.HasPrefix(ep.Addr, "127.0.0.1:") || ep.Secret == "" {
			t.Fatalf("unexpected endpoint: %+v", ep)
		}
		rawOrig, _ := os.ReadFile(prof)
		if string(rawOrig) != orig {
			t.Fatalf("original profile was modified: %s", string(rawOrig))
		}
		m := readJSON(rt)
		exp := m["experimental"].(map[string]any)
		cf := exp["cache_file"].(map[string]any)
		if cf["enabled"] != true || cf["path"] != "cache.db" {
			t.Fatalf("unexpected cache_file: %+v", cf)
		}
		if _, bad := cf["store_selected"]; bad {
			t.Fatal("store_selected must NOT be injected into cache_file")
		}
		services := m["services"].([]any)
		if len(services) != 1 {
			t.Fatalf("expected 1 injected api service, got %d", len(services))
		}
	})

	t.Run("1.14+ reuses non-TLS api service and preserves existing cache_file", func(t *testing.T) {
		prof := writeProfile("p2.json", `{
			"services":[{"type":"api","tag":"my-api","listen":"0.0.0.0","listen_port":9099,"secret":"abc"}],
			"experimental":{"cache_file":{"enabled":true,"path":"custom.db","cache_id":"demo"}}
		}`)
		rt := filepath.Join(dir, "rt2.json")

		ep, err := PrepareRuntimeConfig(prof, rt, "sing-box version 1.14.1")
		if err != nil {
			t.Fatalf("PrepareRuntimeConfig: %v", err)
		}
		if ep.Mode != ControlModeSingBoxAPI || ep.Injected || ep.Addr != "127.0.0.1:9099" || ep.Secret != "abc" {
			t.Fatalf("unexpected reused endpoint: %+v", ep)
		}
		m := readJSON(rt)
		cf := m["experimental"].(map[string]any)["cache_file"].(map[string]any)
		if cf["path"] != "custom.db" || cf["cache_id"] != "demo" {
			t.Fatalf("existing cache_file was overwritten: %+v", cf)
		}
	})

	t.Run("1.14+ ignores TLS-enabled api service and injects loopback api", func(t *testing.T) {
		prof := writeProfile("p3.json", `{
			"services":[{"type":"api","tag":"boxarchive-api","listen":"127.0.0.1","listen_port":9100,"tls":{"enabled":true}}]
		}`)
		rt := filepath.Join(dir, "rt3.json")

		ep, err := PrepareRuntimeConfig(prof, rt, "sing-box version 1.14.0")
		if err != nil {
			t.Fatalf("PrepareRuntimeConfig: %v", err)
		}
		if ep.Mode != ControlModeSingBoxAPI || !ep.Injected {
			t.Fatalf("expected injected api when existing has TLS: %+v", ep)
		}
		services := readJSON(rt)["services"].([]any)
		if len(services) != 2 {
			t.Fatalf("expected 2 services, got %d", len(services))
		}
		second := services[1].(map[string]any)
		if second["tag"] != "boxarchive-api-2" {
			t.Fatalf("expected collision-free tag, got %v", second["tag"])
		}
	})

	t.Run("<1.14 injects clash_api when absent", func(t *testing.T) {
		prof := writeProfile("p4.json", `{"outbounds":[{"type":"direct","tag":"direct"}]}`)
		rt := filepath.Join(dir, "rt4.json")

		ep, err := PrepareRuntimeConfig(prof, rt, "sing-box version 1.12.8")
		if err != nil {
			t.Fatalf("PrepareRuntimeConfig: %v", err)
		}
		if ep.Mode != ControlModeClashAPI || !ep.Injected || !strings.HasPrefix(ep.Addr, "127.0.0.1:") || ep.Secret == "" {
			t.Fatalf("unexpected clash endpoint: %+v", ep)
		}
	})

	t.Run("<1.14 reuses existing clash_api", func(t *testing.T) {
		prof := writeProfile("p5.json", `{"experimental":{"clash_api":{"external_controller":":9095","secret":"s3cr3t"}}}`)
		rt := filepath.Join(dir, "rt5.json")

		ep, err := PrepareRuntimeConfig(prof, rt, "sing-box version 1.11.4")
		if err != nil {
			t.Fatalf("PrepareRuntimeConfig: %v", err)
		}
		if ep.Mode != ControlModeClashAPI || ep.Injected || ep.Addr != "127.0.0.1:9095" || ep.Secret != "s3cr3t" {
			t.Fatalf("unexpected reused clash endpoint: %+v", ep)
		}
	})
}

func TestParseOfflineProxyGroups(t *testing.T) {
	prof := filepath.Join(t.TempDir(), "sub.json")
	content := `{
		"outbounds": [
			{"tag": "Proxy", "type": "selector", "default": "Auto", "outbounds": ["Auto", "JP-1", "Direct"]},
			{"tag": "Auto", "type": "urltest", "outbounds": ["JP-1", "SG-1"]},
			{"tag": "JP-1", "type": "vless"},
			{"tag": "SG-1", "type": "trojan"},
			{"tag": "Direct", "type": "direct"}
		]
	}`
	if err := os.WriteFile(prof, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	groups, err := ParseOfflineProxyGroups(prof)
	if err != nil {
		t.Fatalf("ParseOfflineProxyGroups: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("len(groups) = %d, want 2", len(groups))
	}
	if groups[0].Tag != "Proxy" || !groups[0].Selectable || groups[0].Selected != "Auto" {
		t.Fatalf("unexpected group[0]: %+v", groups[0])
	}
	if groups[0].Items[1].Tag != "JP-1" || groups[0].Items[1].Type != "vless" {
		t.Fatalf("unexpected item[1]: %+v", groups[0].Items[1])
	}
	if groups[1].Tag != "Auto" || groups[1].Selectable || groups[1].Selected != "JP-1" {
		t.Fatalf("unexpected group[1]: %+v", groups[1])
	}
}

func appendProtoVarintField(dst []byte, fieldNum, val uint64) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|0)
	return binary.AppendUvarint(dst, val)
}

func appendProtoMsgField(dst []byte, fieldNum uint64, sub []byte) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|2)
	dst = binary.AppendUvarint(dst, uint64(len(sub)))
	return append(dst, sub...)
}

func TestProxyClientGRPCWeb(t *testing.T) {
	var mu sync.Mutex
	var lastSelect [2]string
	var lastURLTest string

	nowSec := time.Now().Truncate(time.Second).Unix()
	var item1, item2, grp, groupsMsg []byte
	item1 = appendProtoString(item1, 1, "JP-1")
	item1 = appendProtoString(item1, 2, "vless")
	item1 = appendProtoVarintField(item1, 3, uint64(nowSec))
	item1 = appendProtoVarintField(item1, 4, 88)
	item2 = appendProtoString(item2, 1, "US-1")
	item2 = appendProtoString(item2, 2, "trojan")
	item2 = appendProtoVarintField(item2, 4, 240)
	grp = appendProtoString(grp, 1, "Proxy")
	grp = appendProtoString(grp, 2, "selector")
	grp = appendProtoVarintField(grp, 3, 1)
	grp = appendProtoString(grp, 4, "JP-1")
	grp = appendProtoVarintField(grp, 5, 1) // unknown/ignored isExpand
	grp = appendProtoMsgField(grp, 6, item1)
	grp = appendProtoMsgField(grp, 6, item2)
	groupsMsg = appendProtoMsgField(groupsMsg, 1, grp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Grpc-Web") != "1" {
			http.Error(w, "missing x-grpc-web", http.StatusBadRequest)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_, payload, err := readGRPCWebFrame(bytes.NewReader(raw))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/grpc-web+proto")
		switch r.URL.Path {
		case "/daemon.StartedService/SubscribeGroups":
			_, _ = w.Write(encodeGRPCWebFrame(0x00, groupsMsg))
			_, _ = w.Write(encodeGRPCWebFrame(0x80, []byte("grpc-status: 0\r\n")))
		case "/daemon.StartedService/SelectOutbound":
			g, _ := decodeGroupMessage(payload) // field 1=groupTag, 2=outboundTag
			mu.Lock()
			lastSelect = [2]string{g.Tag, g.Type}
			mu.Unlock()
			_, _ = w.Write(encodeGRPCWebFrame(0x80, []byte("grpc-status: 0\r\n")))
		case "/daemon.StartedService/URLTest":
			g, _ := decodeGroupMessage(payload)
			mu.Lock()
			lastURLTest = g.Tag
			mu.Unlock()
			_, _ = w.Write(encodeGRPCWebFrame(0x80, []byte("grpc-status: 0\r\n")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	client := NewProxyClient(ControlEndpoint{
		Mode:   ControlModeSingBoxAPI,
		Addr:   u.Host,
		Secret: "tok123",
	})
	defer client.Close()

	var got []ProxyGroup
	if err := client.SubscribeGroups(context.Background(), func(groups []ProxyGroup) {
		got = groups
	}); err != nil {
		t.Fatalf("SubscribeGroups: %v", err)
	}
	if len(got) != 1 || got[0].Tag != "Proxy" || !got[0].Selectable || got[0].Selected != "JP-1" {
		t.Fatalf("unexpected decoded groups: %+v", got)
	}
	if len(got[0].Items) != 2 || got[0].Items[0].DelayMs != 88 || got[0].Items[1].DelayMs != 240 {
		t.Fatalf("unexpected items: %+v", got[0].Items)
	}
	if got[0].Items[0].DelayTime.Unix() != nowSec {
		t.Fatalf("DelayTime = %v, want unix %d", got[0].Items[0].DelayTime, nowSec)
	}

	if err := client.SelectOutbound(context.Background(), "Proxy", "US-1"); err != nil {
		t.Fatalf("SelectOutbound: %v", err)
	}
	if err := client.TriggerNativeURLTest(context.Background(), "Proxy"); err != nil {
		t.Fatalf("TriggerNativeURLTest: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(lastSelect, [2]string{"Proxy", "us-1"}) {
		t.Fatalf("lastSelect = %v, want [Proxy us-1] (case lowered by decodeGroupMessage)", lastSelect)
	}
	if lastURLTest != "Proxy" {
		t.Fatalf("lastURLTest = %q, want Proxy", lastURLTest)
	}
}

func TestProxyClientClashAPI(t *testing.T) {
	var selectedName string
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer clash-sec" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proxies": map[string]any{
					"GLOBAL":  map[string]any{"name": "GLOBAL", "type": "Selector", "now": "Proxy", "all": []string{"Proxy", "Direct"}},
					"Proxy":   map[string]any{"name": "Proxy", "type": "Selector", "now": "JP-1", "all": []string{"JP-1", "BadNode"}},
					"JP-1":    map[string]any{"name": "JP-1", "type": "Vless", "history": []map[string]any{{"time": "2026-12-19T12:00:00Z", "delay": 112}}},
					"BadNode": map[string]any{"name": "BadNode", "type": "Trojan"},
					"Direct":  map[string]any{"name": "Direct", "type": "Direct"},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/Proxy":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			selectedName = body.Name
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/JP-1/delay":
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 95})
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/BadNode/delay":
			w.WriteHeader(http.StatusGatewayTimeout)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "timeout"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	client := NewProxyClient(ControlEndpoint{
		Mode:   ControlModeClashAPI,
		Addr:   u.Host,
		Secret: "clash-sec",
	})
	defer client.Close()

	groups, err := client.FetchClashGroups(context.Background())
	if err != nil {
		t.Fatalf("FetchClashGroups: %v", err)
	}
	if len(groups) != 2 || groups[0].Tag != "Proxy" || groups[1].Tag != "GLOBAL" {
		t.Fatalf("unexpected group order: %+v", groups)
	}
	if groups[0].Items[0].DelayMs != 112 || groups[0].Items[0].Type != "vless" {
		t.Fatalf("unexpected item: %+v", groups[0].Items[0])
	}

	if err := client.SelectOutbound(context.Background(), "Proxy", "BadNode"); err != nil {
		t.Fatalf("SelectOutbound: %v", err)
	}
	mu.Lock()
	if selectedName != "BadNode" {
		mu.Unlock()
		t.Fatalf("selectedName = %q, want BadNode", selectedName)
	}
	mu.Unlock()

	results := make(map[string]int)
	var resMu sync.Mutex
	client.TestClashGroupDelays(context.Background(), []string{"JP-1", "BadNode"}, "https://www.gstatic.com/generate_204", 2000, func(tag string, delayMs int, err error) {
		resMu.Lock()
		defer resMu.Unlock()
		if err != nil {
			results[tag] = -1
		} else {
			results[tag] = delayMs
		}
	})
	if results["JP-1"] != 95 || results["BadNode"] != -1 {
		t.Fatalf("unexpected delay results: %+v", results)
	}
}
