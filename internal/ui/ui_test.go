package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"boxarchive/assets"
	"boxarchive/internal/app"
	"boxarchive/internal/config"
	"boxarchive/internal/core"
	"boxarchive/internal/sysproxy"
)

func newTestView(t *testing.T, reduceMotion bool) (*AppView, *app.Controller) {
	t.Helper()
	paths := config.NewPaths(filepath.Join(t.TempDir(), "data"))
	store, err := config.OpenStore(paths)
	if err != nil {
		t.Fatal(err)
	}
	if reduceMotion {
		st := store.Snapshot().Settings
		st.ReduceMotion = true
		if err := store.UpdateSettings(st); err != nil {
			t.Fatal(err)
		}
	}
	coreMgr := core.NewManager(core.WithHealthWindow(100 * time.Millisecond))
	t.Cleanup(func() { _ = coreMgr.Stop() })

	ctrl := app.NewController(store, coreMgr, sysproxy.NewController())
	var autostart bool
	ctrl.SetAutostartHooks(
		func() bool { return autostart },
		func(v bool) error { autostart = v; return nil },
	)
	return NewAppView(ctrl), ctrl
}

func TestAppViewSubscriptionsAndModals(t *testing.T) {
	view, ctrl := newTestView(t, true)
	tt := ui.NewTesterWith(view.View, 920, 660, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})

	if !tt.HasText("订阅列表为空") {
		t.Fatalf("expected empty subscription onboarding text, got texts: %v", tt.Texts())
	}

	// Open Create Subscription dialog.
	if err := tt.Click("+ 新建订阅"); err != nil {
		t.Fatalf("click new sub: %v", err)
	}
	if !tt.HasText("新建订阅") {
		t.Fatal("expected create subscription dialog open")
	}

	// Try saving empty form -> inline validation error keeps dialog open.
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click save: %v", err)
	}
	if !tt.HasText("订阅名称不能为空") {
		t.Fatalf("expected validation error, got texts: %v", tt.Texts())
	}

	// Fill valid fields directly into modal draft and uncheck immediate fetch so no network is hit.
	view.subModal.Name = "MySingBox"
	view.subModal.URL = "https://example.com/sub.json"
	view.subModal.UpdateNow = false
	tt.Frame()

	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click save valid: %v", err)
	}
	if view.subModal.Open {
		t.Fatal("expected modal closed after valid save")
	}
	if !tt.HasText("MySingBox") {
		t.Fatalf("expected MySingBox row rendered, got texts: %v", tt.Texts())
	}

	// Open delete confirmation dialog and confirm.
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	if !tt.HasText("确认删除订阅") {
		t.Fatal("expected delete confirmation dialog")
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("click confirm delete: %v", err)
	}

	// Wait briefly for background delete goroutine to persist.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(ctrl.Snapshot().AppState.Subscriptions) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := len(ctrl.Snapshot().AppState.Subscriptions); got != 0 {
		t.Fatalf("expected 0 subscriptions after delete, got %d", got)
	}
}

func TestAppViewTabsAndSettingsValidation(t *testing.T) {
	view, ctrl := newTestView(t, true)
	ctrl.Core().AppendAppLog("info", "测试日志输出行")

	tt := ui.NewTesterWith(view.View, 920, 660, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})

	// Switch to Logs tab and copy.
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click Logs tab: %v", err)
	}
	if !tt.HasText("测试日志输出行") {
		t.Fatalf("expected log line rendered, got: %v", tt.Texts())
	}
	if err := tt.Click("复制日志"); err != nil {
		t.Fatalf("click copy logs: %v", err)
	}
	if tt.Clipboard() == "" {
		t.Fatal("expected clipboard populated with logs")
	}

	// Switch to Settings tab and test Proxy & Update category validation.
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click Settings tab: %v", err)
	}
	if err := tt.Click("代理与更新"); err != nil {
		t.Fatalf("click proxy category: %v", err)
	}
	view.settingsDraft.SysProxyManual = true
	view.settingsPortText = "99999"
	view.settingsDirty = true
	tt.Frame()

	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("click save settings: %v", err)
	}
	if !tt.HasText("手动系统代理端口必须在 1 到 65535 之间") {
		t.Fatalf("expected port validation error, got texts: %v", tt.Texts())
	}

	// Fix port and save cleanly.
	view.settingsPortText = "7890"
	tt.Frame()
	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("click save valid settings: %v", err)
	}
	if ctrl.Snapshot().AppState.Settings.SysProxyPort != 7890 {
		t.Fatalf("expected SysProxyPort=7890, got %d", ctrl.Snapshot().AppState.Settings.SysProxyPort)
	}

	// With ReduceMotion enabled, background breathing animation is static (after toasts settle).
	tt.Advance(5 * time.Second)
	if tt.FramePending() {
		t.Fatal("expected no pending animation frames when ReduceMotion is enabled")
	}

	// Verify GPU hardware acceleration defaults ON (DisableGPU == false) and toggles cleanly.
	if ctrl.Snapshot().AppState.Settings.DisableGPU {
		t.Fatal("expected DisableGPU default false (GPU acceleration ON)")
	}
	if err := tt.Click("系统与外观"); err != nil {
		t.Fatalf("click system category: %v", err)
	}
	if err := tt.Click("启用 GPU 硬件加速"); err != nil {
		t.Fatalf("toggle GPU acceleration switch: %v", err)
	}
	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("save settings after DisableGPU toggle: %v", err)
	}
	if !ctrl.Snapshot().AppState.Settings.DisableGPU {
		t.Fatal("expected DisableGPU=true after toggle and save")
	}
}

func TestAppViewVirtualizedLogsCapAndClear(t *testing.T) {
	view, ctrl := newTestView(t, true)
	ctrl.Core().AppendAppLog("info", "测试日志初始行")

	tt := ui.NewTesterWith(view.View, 920, 660, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})

	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click Logs tab: %v", err)
	}
	if !tt.HasText("测试日志初始行") {
		t.Fatalf("expected initial log line rendered, got: %v", tt.Texts())
	}

	// ClearLogs shrinks log count to 0 and clears rendered rows.
	if err := tt.Click("清空"); err != nil {
		t.Fatalf("click clear logs: %v", err)
	}
	if got := ctrl.Snapshot().LogCount; got != 0 {
		t.Fatalf("expected LogCount=0 after ClearLogs, got %d", got)
	}
	tt.Frame()
	if tt.HasText("测试日志初始行") {
		t.Fatal("expected cleared log row to disappear")
	}

	// Stream 300 logs while Logs tab is active and verify virtualized List + 200-entry ring cap.
	for i := 0; i < 300; i++ {
		ctrl.Core().AppendAppLog("info", fmt.Sprintf("stream-log-%03d", i))
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	if got := ctrl.Snapshot().LogCount; got != 200 {
		t.Fatalf("expected LogCount capped at 200 after 300 streamed logs, got %d", got)
	}
	if tt.HasText("stream-log-000") {
		t.Fatal("expected earliest log stream-log-000 to be evicted by ring cap")
	}
	if !tt.HasText("stream-log-299") {
		t.Fatalf("expected latest log stream-log-299 to remain available, texts: %v", tt.Texts())
	}
}

func makeTestTarGz(t *testing.T, innerPath, content string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	body := []byte(content)
	if err := tw.WriteHeader(&tar.Header{Name: innerPath, Mode: 0o755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestAppViewKernelManagerImportSwitchDeleteAndDownload(t *testing.T) {
	// Verify baked software background caches cleanly and clears on ReleaseAssets().
	baked := getBakedSoftwareBackground(320, 200)
	if baked == nil {
		t.Fatal("expected non-nil baked software background")
	}
	if w, h := ui.ImageSize(baked); w != 320 || h != 200 {
		t.Fatalf("baked background size = (%v, %v), want (320, 200)", w, h)
	}
	ReleaseAssets()
	assetsMu.Lock()
	cleared := baSoftBg == nil
	assetsMu.Unlock()
	if !cleared {
		t.Fatal("expected baSoftBg cleared by ReleaseAssets")
	}

	view, ctrl := newTestView(t, true)

	// Prepare a runnable fake local sing-box binary for import.
	localBin := filepath.Join(t.TempDir(), config.CoreBinaryName())
	if err := os.WriteFile(localBin, []byte("#!/bin/sh\necho \"sing-box version 1.11.0-local\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Prepare a fake GitHub Releases server serving a downloadable tar.gz.
	tgzData, tgzSHA := makeTestTarGz(t, "sing-box-1.11.4-linux-amd64/"+config.CoreBinaryName(), "#!/bin/sh\necho \"sing-box version 1.11.4\"\n")
	var srvURL atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base, _ := srvURL.Load().(string)
		switch r.URL.Path {
		case "/releases":
			payload := []map[string]any{
				{
					"tag_name":     "v1.11.4",
					"name":         "1.11.4",
					"prerelease":   false,
					"published_at": time.Now(),
					"assets": []map[string]any{
						{
							"name":                 "sing-box-1.11.4-linux-amd64.tar.gz",
							"browser_download_url": base + "/dl.tar.gz",
							"digest":               "sha256:" + tgzSHA,
							"size":                 len(tgzData),
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(payload)
		case "/dl.tar.gz":
			_, _ = w.Write(tgzData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL.Store(srv.URL)

	ctrl.SetReleaseClient(&core.ReleaseClient{
		ReleasesAPIURL: srv.URL + "/releases",
		GOOS:           "linux",
		GOARCH:         "amd64",
	})

	tt := ui.NewTesterWith(view.View, 920, 660, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})

	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click Settings tab: %v", err)
	}
	if !tt.HasText("当前 sing-box 内核") {
		t.Fatalf("expected kernel manager section in settings, texts: %v", tt.Texts())
	}

	// Import local core via modal.
	if err := tt.Click("导入本地内核"); err != nil {
		t.Fatalf("open import modal: %v", err)
	}
	view.coreImportModal.Path = localBin
	view.coreImportModal.Name = "LocalCore"
	tt.Frame()
	if err := tt.Click("校验并导入"); err != nil {
		t.Fatalf("submit import modal: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if len(ctrl.Snapshot().AppState.ManagedCores) == 1 && !view.coreImportModal.Open {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap1 := ctrl.Snapshot()
	if len(snap1.AppState.ManagedCores) != 1 || snap1.AppState.ActiveCoreID == "" {
		t.Fatalf("expected 1 imported & auto-activated core, got cores=%d active=%q", len(snap1.AppState.ManagedCores), snap1.AppState.ActiveCoreID)
	}
	importedID := snap1.AppState.ActiveCoreID

	// Open online releases modal and download v1.11.4.
	if err := tt.Click("在线下载版本"); err != nil {
		t.Fatalf("open releases modal: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("v1.11.4") && tt.HasText("下载安装") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := tt.Click("下载安装"); err != nil {
		t.Fatalf("click download release: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if len(ctrl.Snapshot().AppState.ManagedCores) == 2 && !ctrl.Snapshot().CoreDownload.Active {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := len(ctrl.Snapshot().AppState.ManagedCores); got != 2 {
		t.Fatalf("expected 2 managed cores after download, got %d (dl=%+v)", got, ctrl.Snapshot().CoreDownload)
	}
	dlPath := ctrl.Store().Paths().CoreBinaryPath("v1.11.4")
	if _, err := os.Stat(dlPath); err != nil {
		t.Fatalf("expected downloaded binary at %s: %v", dlPath, err)
	}

	// Activate downloaded v1.11.4 and close releases modal.
	if err := tt.Click("立即启用"); err != nil {
		t.Fatalf("click activate downloaded core: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Snapshot().AppState.ActiveCoreID != importedID {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if ctrl.Snapshot().AppState.ActiveCoreID == importedID {
		t.Fatal("expected active core switched to downloaded v1.11.4")
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("close releases modal: %v", err)
	}
	tt.Frame()

	// Delete the now-inactive imported core and verify original external file stays intact.
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("click delete imported core: %v", err)
	}
	if err := tt.Click("确认删除"); err != nil {
		t.Fatalf("confirm delete imported core: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(ctrl.Snapshot().AppState.ManagedCores) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := len(ctrl.Snapshot().AppState.ManagedCores); got != 1 {
		t.Fatalf("expected 1 core after deleting imported entry, got %d", got)
	}
	if _, err := os.Stat(localBin); err != nil {
		t.Fatalf("expected original imported binary preserved on disk, err=%v", err)
	}
}

func TestAppViewLogsANSIRenderingAndCopy(t *testing.T) {
	view, ctrl := newTestView(t, true)

	// Build a minimal cross-platform fake sing-box emitting ANSI-colored output.
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	code := `package main
import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)
func main() {
	fmt.Println("+0800 2026-12-19 20:16:24 \x1b[36mINFO\x1b[0m [\x1b[38;5;225m4203691985\x1b[0m 271ms] outbound/vless: outbound connection to api.github.com:443")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	select {
	case <-sig:
	case <-time.After(10 * time.Second):
	}
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, config.CoreBinaryName())
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	if out, err := exec.Command(goBin, "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("build ansi log emitter: %v\n%s", err, string(out))
	}
	cfgPath := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Core().Start(bin, cfgPath, filepath.Join(dir, "work")); err != nil {
		t.Fatalf("start ansi log emitter: %v", err)
	}
	defer ctrl.Core().Stop()

	tt := ui.NewTesterWith(view.View, 920, 660, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	if err := tt.Click("日志"); err != nil {
		t.Fatalf("click Logs tab: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		if tt.HasText("INFO [4203691985 271ms]") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("INFO [4203691985 271ms]") {
		t.Fatalf("expected clean ANSI-rendered log line, got texts: %v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "[36m") || strings.Contains(txt, "[38;5;225m") || strings.Contains(txt, "+0800 2026-12-19") {
			t.Fatalf("unexpected raw escape or duplicate timestamp in UI text: %q", txt)
		}
	}

	if err := tt.Click("复制日志"); err != nil {
		t.Fatalf("click copy logs: %v", err)
	}
	clip := tt.Clipboard()
	if !strings.Contains(clip, "INFO [4203691985 271ms]") {
		t.Fatalf("expected clean log line in clipboard, got: %q", clip)
	}
	if strings.Contains(clip, "\x1b") || strings.Contains(clip, "[36m") || strings.Contains(clip, "+0800 2026-12-19") {
		t.Fatalf("clipboard contains raw ANSI or duplicate timestamp: %q", clip)
	}
}

func TestAppViewProxiesOfflinePreviewAndLiveControl(t *testing.T) {
	paths := config.NewPaths(filepath.Join(t.TempDir(), "data"))
	store, err := config.OpenStore(paths)
	if err != nil {
		t.Fatal(err)
	}
	st := store.Snapshot().Settings
	st.ReduceMotion = true
	if err := store.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}

	sub, err := store.UpsertSubscription(config.Subscription{
		Name: "DemoSub",
		URL:  "https://example.com/demo.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	profile := `{
		"inbounds": [{"type": "mixed", "listen": "127.0.0.1", "listen_port": 7890}],
		"outbounds": [
			{"tag": "Proxy", "type": "selector", "default": "JP-1", "outbounds": ["JP-1", "SG-2", "Auto"]},
			{"tag": "Auto", "type": "urltest", "outbounds": ["JP-1", "SG-2"]},
			{"tag": "JP-1", "type": "vless"},
			{"tag": "SG-2", "type": "trojan"}
		]
	}`
	if err := os.WriteFile(paths.ProfilePath(sub.ID), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}

	coreMgr := core.NewManager(core.WithHealthWindow(100 * time.Millisecond))
	t.Cleanup(func() { _ = coreMgr.Stop() })
	ctrl := app.NewController(store, coreMgr, sysproxy.NewController())
	ctrl.SetAutostartHooks(func() bool { return false }, func(bool) error { return nil })

	// With an existing subscription, default active tab should be TabProxies.
	view := NewAppView(ctrl)
	if view.activeTab != TabProxies {
		t.Fatalf("expected default activeTab=TabProxies, got %v", view.activeTab)
	}

	tt := ui.NewTesterWith(view.View, 980, 680, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})

	if !tt.HasText("离线预览") {
		t.Fatalf("expected offline preview badge, texts: %v", tt.Texts())
	}
	if !tt.HasText("立即启动内核") {
		t.Fatalf("expected start core banner button, texts: %v", tt.Texts())
	}
	if !tt.HasText("JP-1") || !tt.HasText("SG-2") {
		t.Fatalf("expected offline preview nodes JP-1 & SG-2, texts: %v", tt.Texts())
	}

	// Switch group to Auto.
	if err := tt.Click("Auto"); err != nil {
		t.Fatalf("click Auto group: %v", err)
	}
	if view.selectedProxyGroup != "Auto" {
		t.Fatalf("selectedProxyGroup = %q, want Auto", view.selectedProxyGroup)
	}

	// Filter nodes via search box and toggle sort order.
	view.proxySearch = "sg"
	tt.Frame()
	if !tt.HasText("共 1 项") || !tt.HasText("测速 SG-2") || tt.HasText("测速 JP-1") {
		t.Fatalf("expected search filter 'sg' to keep only SG-2 node card, texts: %v", tt.Texts())
	}
	view.proxySearch = ""
	if err := tt.Click("默认顺序"); err != nil {
		t.Fatalf("click sort toggle: %v", err)
	}
	if !view.proxySortByDelay || !tt.HasText("延迟升序") {
		t.Fatal("expected sort toggled to 延迟升序")
	}

	// Verify delay test settings validation & persistence under 设置 -> 代理与更新.
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click Settings tab: %v", err)
	}
	if err := tt.Click("代理与更新"); err != nil {
		t.Fatalf("click proxy category: %v", err)
	}
	if !tt.HasText("节点延迟测试（Clash API 回退）") {
		t.Fatalf("expected delay test settings section, texts: %v", tt.Texts())
	}
	view.settingsDelayTimeoutText = "100"
	view.settingsDirty = true
	tt.Frame()
	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("click save invalid timeout: %v", err)
	}
	if !tt.HasText("测速超时必须在 500 到 30000 毫秒之间") {
		t.Fatalf("expected delay timeout validation error, texts: %v", tt.Texts())
	}
	view.settingsDraft.DelayTestURL = "https://cp.cloudflare.com/generate_204"
	view.settingsDelayTimeoutText = "3000"
	tt.Frame()
	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("click save valid delay settings: %v", err)
	}
	saved := ctrl.Snapshot().AppState.Settings
	if saved.DelayTestURL != "https://cp.cloudflare.com/generate_204" || saved.DelayTestTimeoutMs != 3000 {
		t.Fatalf("unexpected saved delay test settings: %+v", saved)
	}
}

func TestEmojiFontFamilyHelpersAndSoftEmbed(t *testing.T) {
	orig := emojiFontLoaded.Load()
	t.Cleanup(func() { emojiFontLoaded.Store(orig) })

	emojiFontLoaded.Store(false)
	if got := UIFontFamily(); got != "" {
		t.Fatalf("UIFontFamily(unloaded) = %q, want empty", got)
	}
	if got := MonoFontFamily(); got != "monospace" {
		t.Fatalf("MonoFontFamily(unloaded) = %q, want monospace", got)
	}

	emojiFontLoaded.Store(true)
	if got := UIFontFamily(); got != "system-ui, "+EmojiFontFamily {
		t.Fatalf("UIFontFamily(loaded) = %q, want system-ui, %s", got, EmojiFontFamily)
	}
	if got := MonoFontFamily(); got != "monospace, "+EmojiFontFamily {
		t.Fatalf("MonoFontFamily(loaded) = %q, want monospace, %s", got, EmojiFontFamily)
	}

	// RegisterEmbeddedFonts must be idempotent and never panic even on headless Linux.
	_ = RegisterEmbeddedFonts()
	_ = RegisterEmbeddedFonts()

	if data := assets.EmojiFontTTF(); len(data) > 0 {
		if len(data) < 4 || string(data[:4]) != "\x00\x01\x00\x00" {
			t.Fatalf("embedded font does not start with TrueType sfnt signature")
		}
		sum := sha256.Sum256(data)
		const wantSHA = "6d90152ee0d29e82fe2a87793af5aa4b7ad13e6538360889e141e81ed299ee8e"
		if got := hex.EncodeToString(sum[:]); got != wantSHA {
			t.Fatalf("embedded font SHA256 = %s, want %s", got, wantSHA)
		}
	}
}

func TestSettingsPreprocessMixedOverrideAndMirrorDebounce(t *testing.T) {
	view, ctrl := newTestView(t, true)
	ctrl.SetReleaseClient(&core.ReleaseClient{
		ReleasesAPIURL: "http://127.0.0.1:1/releases", // unreachable; not needed for focus/debounce test
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
	})

	tt := ui.NewTesterWith(view.View, 980, 1280, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})

	// 1. Settings -> 代理与更新: preprocess + mixed override toggle, validation, and save.
	if err := tt.Click("设置"); err != nil {
		t.Fatalf("click Settings: %v", err)
	}
	if err := tt.Click("代理与更新"); err != nil {
		t.Fatalf("click proxy category: %v", err)
	}
	if !tt.HasText("订阅配置预处理 / 覆写") || !tt.HasText("监听端口覆写（mixed 入站）") {
		t.Fatalf("expected preprocess & mixed override groups, texts: %v", tt.Texts())
	}
	if tt.HasText("允许局域网连接（监听 0.0.0.0）") {
		t.Fatal("LAN switch should be hidden before enabling mixed port override")
	}

	if err := tt.Click("开启监听端口覆写"); err != nil {
		t.Fatalf("toggle mixed override: %v", err)
	}
	if !tt.HasText("允许局域网连接（监听 0.0.0.0）") {
		t.Fatalf("expected LAN switch revealed after enabling override, texts: %v", tt.Texts())
	}
	if err := tt.Click("开启局域网连接（监听 0.0.0.0）"); err != nil {
		t.Fatalf("toggle allow LAN: %v", err)
	}

	// Out-of-range port rejected cleanly.
	view.settingsMixedPortText = "99999"
	view.settingsDirty = true
	tt.Frame()
	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("save invalid mixed port: %v", err)
	}
	if !tt.HasText("监听端口覆写端口必须在 1 到 65535 之间") {
		t.Fatalf("expected mixed port validation error, texts: %v", tt.Texts())
	}

	// Valid settings persisted cleanly.
	view.settingsDraft.PreprocessCmd = `jq '.log.level = "info"'`
	view.settingsMixedPortText = "10888"
	tt.Frame()
	if err := tt.Click("保存设置"); err != nil {
		t.Fatalf("save valid settings: %v", err)
	}
	saved := ctrl.Snapshot().AppState.Settings
	if !saved.OverrideMixedPort || !saved.MixedAllowLAN || saved.MixedListenPort != 10888 || saved.PreprocessCmd != `jq '.log.level = "info"'` {
		t.Fatalf("unexpected saved settings: %+v", saved)
	}

	// 2. Kernel releases modal: typing into GitHub mirror must NOT save/notify per keystroke,
	//    and flushing via close persists once.
	if err := tt.Click("内核与路径"); err != nil {
		t.Fatalf("click kernel category: %v", err)
	}
	if err := tt.Click("在线下载版本"); err != nil {
		t.Fatalf("open releases modal: %v", err)
	}
	baseNoticeID := ctrl.Snapshot().Notice.ID
	if err := tt.Click("GitHub 加速镜像地址"); err != nil {
		t.Fatalf("focus mirror input: %v", err)
	}
	tt.Type("https://mirror.example.com")
	tt.Frame()
	if !view.coreRelModal.MirrorDirty {
		t.Fatal("expected MirrorDirty=true while typing")
	}
	if got := ctrl.Snapshot().Notice.ID; got != baseNoticeID {
		t.Fatalf("must NOT emit save notice per keystroke, base=%d got=%d", baseNoticeID, got)
	}
	if got := ctrl.Snapshot().AppState.Settings.GitHubMirrorURL; got != "" {
		t.Fatalf("must NOT persist mirror URL while still typing, got %q", got)
	}

	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("close releases modal: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Snapshot().AppState.Settings.GitHubMirrorURL == "https://mirror.example.com" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := ctrl.Snapshot().AppState.Settings.GitHubMirrorURL; got != "https://mirror.example.com" {
		t.Fatalf("expected mirror URL flushed on close, got %q", got)
	}
	if got := ctrl.Snapshot().Notice.ID; got != baseNoticeID+1 {
		t.Fatalf("expected exactly 1 save notice after flushing mirror URL, base=%d got=%d", baseNoticeID, got)
	}
}
