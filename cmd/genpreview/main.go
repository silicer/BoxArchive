// Command genpreview renders deterministic headless UI previews of BoxArchive
// using github.com/egoist/mygo/ui's Tester renderer (ideal on windows-latest
// where DirectWrite renders native Microsoft YaHei text).
package main

import (
	"flag"
	"fmt"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
	"boxarchive/internal/config"
	"boxarchive/internal/core"
	"boxarchive/internal/sysproxy"
	uiview "boxarchive/internal/ui"
)

func main() {
	outDir := flag.String("out", "docs", "output directory for preview PNGs")
	scaleFlag := flag.Float64("scale", 1.5, "render scale factor")
	flag.Parse()

	if err := run(*outDir, float32(*scaleFlag)); err != nil {
		log.Fatal(err)
	}
}

func run(outDir string, scale float32) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	tmpRoot, err := os.MkdirTemp("", "boxarchive-preview-*")
	if err != nil {
		return fmt.Errorf("create temp data dir: %w", err)
	}
	defer os.RemoveAll(tmpRoot)

	paths := config.NewPaths(filepath.Join(tmpRoot, "data"))
	store, err := config.OpenStore(paths)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}

	st := store.Snapshot().Settings
	st.ReduceMotion = true
	if err := store.UpdateSettings(st); err != nil {
		return fmt.Errorf("update settings: %w", err)
	}

	sub1, err := store.UpsertSubscription(config.Subscription{
		Name:          "Schale 主力订阅",
		URL:           "https://sub.example.com/sing-box/main.json",
		AutoUpdate:    true,
		IntervalHours: 12,
		ProxyMode:     config.ProxyModeInherit,
	})
	if err != nil {
		return fmt.Errorf("add sub1: %w", err)
	}
	now := time.Now()
	if err := store.MutateSubscription(sub1.ID, func(s *config.Subscription) {
		s.HasConfig = true
		s.LastStatus = config.SubStatusOK
		s.LastChecked = now.Add(-2 * time.Hour)
		s.LastUpdated = now.Add(-2 * time.Hour)
		s.UserInfo = config.SubUserInfo{
			Present:  true,
			Upload:   12_884_901_888,
			Download: 73_229_192_396,
			Total:    214_748_364_800,
			Expire:   time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC).Unix(),
		}
	}); err != nil {
		return fmt.Errorf("mutate sub1: %w", err)
	}
	demoProfile := `{
  "inbounds": [{"type": "mixed", "listen": "127.0.0.1", "listen_port": 7890}],
  "outbounds": [
    {
      "tag": "Proxy",
      "type": "selector",
      "default": "🇯🇵 日本 01 · Tokyo",
      "outbounds": [
        "⚡ 自动测速",
        "🇯🇵 日本 01 · Tokyo",
        "🇭🇰 香港 01 · HKG",
        "🇸🇬 新加坡 01 · SGP",
        "🇺🇸 美国 01 · LAX",
        "🇹🇼 台湾 01 · TPE",
        "🇬🇧 英国 01 · LON",
        "Direct"
      ]
    },
    {
      "tag": "⚡ 自动测速",
      "type": "urltest",
      "outbounds": [
        "🇯🇵 日本 01 · Tokyo",
        "🇭🇰 香港 01 · HKG",
        "🇸🇬 新加坡 01 · SGP",
        "🇺🇸 美国 01 · LAX"
      ]
    },
    {"tag": "🇯🇵 日本 01 · Tokyo", "type": "vless"},
    {"tag": "🇭🇰 香港 01 · HKG", "type": "trojan"},
    {"tag": "🇸🇬 新加坡 01 · SGP", "type": "hysteria2"},
    {"tag": "🇺🇸 美国 01 · LAX", "type": "vless"},
    {"tag": "🇹🇼 台湾 01 · TPE", "type": "shadowsocks"},
    {"tag": "🇬🇧 英国 01 · LON", "type": "trojan"},
    {"tag": "Direct", "type": "direct"}
  ]
}`
	if err := os.WriteFile(paths.ProfilePath(sub1.ID), []byte(demoProfile), 0o600); err != nil {
		return fmt.Errorf("write demo profile: %w", err)
	}

	sub2, err := store.UpsertSubscription(config.Subscription{
		Name:          "Millennium 备用节点",
		URL:           "https://sub.example.com/sing-box/backup.json",
		AutoUpdate:    true,
		IntervalHours: 24,
		ProxyMode:     config.ProxyModeDirect,
	})
	if err != nil {
		return fmt.Errorf("add sub2: %w", err)
	}
	if err := store.MutateSubscription(sub2.ID, func(s *config.Subscription) {
		s.HasConfig = true
		s.LastStatus = config.SubStatusOK
		s.LastChecked = now.Add(-6 * time.Hour)
		s.LastUpdated = now.Add(-6 * time.Hour)
	}); err != nil {
		return fmt.Errorf("mutate sub2: %w", err)
	}

	core1, err := store.UpsertCore(config.ManagedCore{
		Name:        "v1.11.4",
		Tag:         "v1.11.4",
		Version:     "sing-box version 1.11.4",
		Source:      config.CoreSourceDownload,
		InstalledAt: now.Add(-24 * time.Hour),
	})
	if err != nil {
		return fmt.Errorf("add core1: %w", err)
	}
	if _, err := store.UpsertCore(config.ManagedCore{
		Name:        "sing-box 1.12.0-beta.1",
		Version:     "sing-box version 1.12.0-beta.1",
		Source:      config.CoreSourceImport,
		Path:        `C:\Tools\sing-box\sing-box.exe`,
		PreRelease:  true,
		InstalledAt: now.Add(-12 * time.Hour),
	}); err != nil {
		return fmt.Errorf("add core2: %w", err)
	}
	if err := store.SetActiveCore(core1.ID); err != nil {
		return fmt.Errorf("set active core: %w", err)
	}

	coreMgr := core.NewManager()
	defer coreMgr.Stop()
	coreMgr.AppendAppLog("info", "sing-box 内核 v1.11.4 校验通过")
	coreMgr.AppendAppLog("info", "订阅「Schale 主力订阅」sing-box check 校验通过（入站 mixed 127.0.0.1:7890）")
	coreMgr.AppendAppLog("info", "已启用定时更新调度器（自动检查过期订阅）")
	coreMgr.AppendRawCoreLog("+0800 2026-12-19 20:16:24 \x1b[36mINFO\x1b[0m [\x1b[38;5;225m4203691985\x1b[0m 271ms] outbound/vless[🇯🇵 日本 01 · Tokyo]: outbound connection to api.github.com:443")
	coreMgr.AppendRawCoreLog("+0800 2026-12-19 20:16:25 \x1b[36mINFO\x1b[0m [\x1b[38;5;159m1982045123\x1b[0m 84ms] outbound/trojan[🇭🇰 香港 01 · HKG]: outbound connection to www.gstatic.com:443")
	coreMgr.AppendRawCoreLog("+0800 2026-12-19 20:16:26 \x1b[33mWARN\x1b[0m [\x1b[38;5;222m7731904412\x1b[0m 1.2s] outbound/hysteria2[🇸🇬 新加坡 01 · SGP]: retry handshake after timeout")

	ctrl := app.NewController(store, coreMgr, sysproxy.NewController())
	ctrl.SetAutostartHooks(
		func() bool { return true },
		func(bool) error { return nil },
	)

	view := uiview.NewAppView(ctrl)
	tt := ui.NewTesterWith(view.View, 920, 660, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.SetLocale("zh-CN")
	tt.SetScale(scale)
	tt.Frame()

	if err := savePNG(filepath.Join(outDir, "preview-proxies.png"), tt); err != nil {
		return err
	}

	if err := tt.Click("订阅"); err != nil {
		return fmt.Errorf("click subscriptions tab: %w", err)
	}
	tt.Frame()
	if err := savePNG(filepath.Join(outDir, "preview-subscriptions.png"), tt); err != nil {
		return err
	}

	if err := tt.Click("设置"); err != nil {
		return fmt.Errorf("click settings tab: %w", err)
	}
	tt.Frame()
	if err := savePNG(filepath.Join(outDir, "preview-kernel.png"), tt); err != nil {
		return err
	}

	if err := tt.Click("日志"); err != nil {
		return fmt.Errorf("click logs tab: %w", err)
	}
	tt.Frame()
	if err := savePNG(filepath.Join(outDir, "preview-logs.png"), tt); err != nil {
		return err
	}

	fmt.Printf("Saved 4 preview PNGs to %s (scale=%.2f, emojiFontLoaded=%v)\n", outDir, scale, uiview.EmojiFontLoaded())
	return nil
}

func savePNG(path string, tt *ui.Tester) error {
	img := tt.Image()
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	return nil
}
