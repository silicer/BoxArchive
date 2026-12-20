package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"boxarchive/internal/config"
	"boxarchive/internal/core"
	"boxarchive/internal/sysproxy"
)

func setupFakeEnv(t *testing.T) (binPath string, paths *config.Paths, store *config.Store) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake sing-box test runs on unix")
	}

	tmp := t.TempDir()
	fakeBinDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake gsettings so sysproxy.Controller never touches host desktop settings.
	fakeGSettings := filepath.Join(fakeBinDir, "gsettings")
	if err := os.WriteFile(fakeGSettings, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Fake sing-box binary supporting version, check, and run.
	binPath = filepath.Join(fakeBinDir, "sing-box")
	script := `#!/bin/sh
case "$1" in
  version)
    echo "sing-box version 1.13.9"
    exit 0
    ;;
  check)
    exit 0
    ;;
  run)
    trap 'exit 0' TERM INT
    sleep 30
    ;;
  *)
    exit 0
    ;;
esac
`
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	paths = config.NewPaths(filepath.Join(tmp, "data"))
	var err error
	store, err = config.OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if err := store.UpdateSettings(config.Settings{
		SingBoxPath: binPath,
	}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	return binPath, paths, store
}

func writeValidProfile(t *testing.T, paths *config.Paths, subID string) {
	t.Helper()
	content := `{
		"inbounds": [{"type": "mixed", "listen": "127.0.0.1", "listen_port": 17890}],
		"outbounds": [
			{"tag": "Proxy", "type": "selector", "outbounds": ["Direct"]},
			{"tag": "Direct", "type": "direct"}
		]
	}`
	if err := os.WriteFile(paths.ProfilePath(subID), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownVsStopCorePersistence(t *testing.T) {
	_, paths, store := setupFakeEnv(t)
	sub, err := store.UpsertSubscription(config.Subscription{
		Name: "Primary",
		URL:  "https://example.com/sub.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeValidProfile(t, paths, sub.ID)
	if err := store.MutateSubscription(sub.ID, func(s *config.Subscription) {
		s.HasConfig = true
		s.LastStatus = config.SubStatusOK
	}); err != nil {
		t.Fatal(err)
	}

	mgr := core.NewManager(core.WithHealthWindow(80 * time.Millisecond))
	ctrl := NewController(store, mgr, sysproxy.NewController())
	ctrl.SetAutostartHooks(func() bool { return false }, func(bool) error { return nil })

	if err := ctrl.ToggleSystemProxy(); err != nil {
		t.Fatalf("ToggleSystemProxy enable: %v", err)
	}
	if !mgr.IsRunning() {
		t.Fatal("expected core running after enabling system proxy")
	}
	snap := store.Snapshot()
	if !snap.LastCoreRunning || !snap.LastSysProxyEnabled {
		t.Fatalf("expected flags true while running+sysproxy, got %+v", snap)
	}

	// Shutdown stops core & disables OS proxy, but preserves both flags for next launch.
	ctrl.Shutdown()
	if mgr.IsRunning() {
		t.Fatal("expected core stopped after Shutdown")
	}
	if on, _ := ctrl.sysProxy.Status(); on {
		t.Fatal("expected OS system proxy disabled after Shutdown")
	}
	snap = store.Snapshot()
	if !snap.LastCoreRunning || !snap.LastSysProxyEnabled {
		t.Fatalf("Shutdown must preserve LastCoreRunning & LastSysProxyEnabled, got running=%v sysproxy=%v", snap.LastCoreRunning, snap.LastSysProxyEnabled)
	}

	// Explicit StopCore clears both flags.
	mgr2 := core.NewManager(core.WithHealthWindow(80 * time.Millisecond))
	ctrl2 := NewController(store, mgr2, sysproxy.NewController())
	defer ctrl2.Shutdown()
	if err := ctrl2.StopCore(); err != nil {
		t.Fatalf("StopCore: %v", err)
	}
	snap2 := store.Snapshot()
	if snap2.LastCoreRunning || snap2.LastSysProxyEnabled {
		t.Fatalf("StopCore must clear both flags, got running=%v sysproxy=%v", snap2.LastCoreRunning, snap2.LastSysProxyEnabled)
	}
}

func TestHandleStartupAutoStartFallbackAndSysProxyRestore(t *testing.T) {
	t.Run("does not auto-start when LastCoreRunning is false", func(t *testing.T) {
		_, paths, store := setupFakeEnv(t)
		sub, _ := store.UpsertSubscription(config.Subscription{Name: "A", URL: "https://example.com/a"})
		writeValidProfile(t, paths, sub.ID)
		_ = store.MutateSubscription(sub.ID, func(s *config.Subscription) {
			s.HasConfig = true
			s.LastStatus = config.SubStatusOK
		})
		_ = store.SetLastCoreRunning(false)

		mgr := core.NewManager(core.WithHealthWindow(80 * time.Millisecond))
		ctrl := NewController(store, mgr, sysproxy.NewController())
		defer ctrl.Shutdown()

		ctrl.HandleStartup(true) // even openedAtLogin should honor LastCoreRunning
		time.Sleep(200 * time.Millisecond)
		if mgr.IsRunning() {
			t.Fatal("expected core NOT to auto-start when LastCoreRunning == false")
		}
	})

	t.Run("falls back to first valid sub and restores sysproxy", func(t *testing.T) {
		_, paths, store := setupFakeEnv(t)
		badSub, _ := store.UpsertSubscription(config.Subscription{Name: "Bad", URL: "https://example.com/bad"})
		goodSub, _ := store.UpsertSubscription(config.Subscription{Name: "Good", URL: "https://example.com/good"})
		writeValidProfile(t, paths, goodSub.ID)
		_ = store.MutateSubscription(badSub.ID, func(s *config.Subscription) {
			s.HasConfig = true
			s.LastStatus = config.SubStatusError
		})
		_ = store.MutateSubscription(goodSub.ID, func(s *config.Subscription) {
			s.HasConfig = true
			s.LastStatus = config.SubStatusOK
		})
		_ = store.SetActive(badSub.ID)
		_ = store.SetLastCoreRunning(true)
		_ = store.SetLastSysProxyEnabled(true)

		mgr := core.NewManager(core.WithHealthWindow(80 * time.Millisecond))
		ctrl := NewController(store, mgr, sysproxy.NewController())
		defer ctrl.Shutdown()

		ctrl.HandleStartup(false)

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if mgr.IsRunning() {
				if on, _ := ctrl.sysProxy.Status(); on {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
		if !mgr.IsRunning() {
			t.Fatal("expected core to auto-start when LastCoreRunning == true")
		}
		if got := store.Snapshot().ActiveSubID; got != goodSub.ID {
			t.Fatalf("ActiveSubID = %q, want fallback %q", got, goodSub.ID)
		}
		if on, ep := ctrl.sysProxy.Status(); !on || ep.Port != 17890 {
			t.Fatalf("expected system proxy restored on 17890, got on=%v ep=%+v", on, ep)
		}
	})
}

func TestOverrideMixedPortPreprocessReloadAndDownloadPrefsNoop(t *testing.T) {
	_, paths, store := setupFakeEnv(t)
	sub, err := store.UpsertSubscription(config.Subscription{
		Name: "OverrideSub",
		URL:  "https://example.com/override.json",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeValidProfile(t, paths, sub.ID)
	rawOrig, _ := os.ReadFile(paths.ProfilePath(sub.ID))
	if err := os.WriteFile(paths.RawProfilePath(sub.ID), rawOrig, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = store.MutateSubscription(sub.ID, func(s *config.Subscription) {
		s.HasConfig = true
		s.LastStatus = config.SubStatusOK
	})

	mgr := core.NewManager(core.WithHealthWindow(80 * time.Millisecond))
	ctrl := NewController(store, mgr, sysproxy.NewController())
	ctrl.SetAutostartHooks(func() bool { return false }, func(bool) error { return nil })
	defer ctrl.Shutdown()

	// 1. UpdateCoreDownloadPrefs is a no-op when values are unchanged.
	beforeNotice := ctrl.Snapshot().Notice.ID
	cur := store.Snapshot().Settings
	if err := ctrl.UpdateCoreDownloadPrefs(cur.CoreProxyMode, cur.GitHubMirrorURL, cur.CoreIncludePreRelease); err != nil {
		t.Fatalf("noop UpdateCoreDownloadPrefs: %v", err)
	}
	if afterNotice := ctrl.Snapshot().Notice.ID; afterNotice != beforeNotice {
		t.Fatalf("expected no notice on unchanged prefs, before=%d after=%d", beforeNotice, afterNotice)
	}

	// 2. ResolveProxyEndpoint honors OverrideMixedPort (always 127.0.0.1 even with AllowLAN), while SysProxyManual wins.
	st := store.Snapshot().Settings
	st.OverrideMixedPort = true
	st.MixedListenPort = 18888
	st.MixedAllowLAN = true
	if err := store.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}
	ep, err := ctrl.ResolveProxyEndpoint()
	if err != nil || ep.Host != "127.0.0.1" || ep.Port != 18888 {
		t.Fatalf("ResolveProxyEndpoint(override) = (%+v, %v), want 127.0.0.1:18888", ep, err)
	}
	st.SysProxyManual = true
	st.SysProxyHost = "127.0.0.1"
	st.SysProxyPort = 19999
	if err := store.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}
	epManual, err := ctrl.ResolveProxyEndpoint()
	if err != nil || epManual.Port != 19999 {
		t.Fatalf("expected SysProxyManual to win over OverrideMixedPort, got (%+v, %v)", epManual, err)
	}

	// Disable manual override and start core + sysproxy.
	st.SysProxyManual = false
	st.OverrideMixedPort = false
	if err := store.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.ToggleSystemProxy(); err != nil {
		t.Fatalf("ToggleSystemProxy: %v", err)
	}

	// 3. Saving OverrideMixedPort while running triggers smooth reload & updates runtime json + sysproxy.
	st = store.Snapshot().Settings
	st.OverrideMixedPort = true
	st.MixedListenPort = 18999
	st.MixedAllowLAN = true
	if err := ctrl.SaveSettings(st); err != nil {
		t.Fatalf("SaveSettings(mixed override): %v", err)
	}
	rtPath := paths.RuntimeConfigPath(sub.ID)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(rtPath); err == nil {
			var m map[string]any
			if json.Unmarshal(data, &m) == nil {
				if inbs, ok := m["inbounds"].([]any); ok && len(inbs) > 0 {
					in0 := inbs[0].(map[string]any)
					if in0["listen_port"] == float64(18999) && in0["listen"] == "0.0.0.0" {
						if on, spEp := ctrl.sysProxy.Status(); on && spEp.Port == 18999 {
							break
						}
					}
				}
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	data, _ := os.ReadFile(rtPath)
	var rt map[string]any
	_ = json.Unmarshal(data, &rt)
	in0 := rt["inbounds"].([]any)[0].(map[string]any)
	if in0["listen_port"] != float64(18999) || in0["listen"] != "0.0.0.0" {
		t.Fatalf("expected runtime mixed inbound overridden to 0.0.0.0:18999, got %+v", in0)
	}
	if on, spEp := ctrl.sysProxy.Status(); !on || spEp.Port != 18999 {
		t.Fatalf("expected sysproxy synced to 18999, got on=%v ep=%+v", on, spEp)
	}

	// 4. Saving valid PreprocessCmd reprocesses from .raw and reloads cleanly; failing one preserves profile & running core.
	st = store.Snapshot().Settings
	st.PreprocessCmd = `cat >/dev/null; printf '{"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":17890}],"outbounds":[{"type":"direct","tag":"Direct"}],"pp_ok":true}'`
	if err := ctrl.SaveSettings(st); err != nil {
		t.Fatalf("SaveSettings(valid preprocess): %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pData, _ := os.ReadFile(paths.ProfilePath(sub.ID))
		if len(pData) > 0 && string(pData) != string(rawOrig) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	profGood, _ := os.ReadFile(paths.ProfilePath(sub.ID))
	var profMap map[string]any
	if err := json.Unmarshal(profGood, &profMap); err != nil || profMap["pp_ok"] != true {
		t.Fatalf("expected preprocessed profile committed, got %s", string(profGood))
	}

	st = store.Snapshot().Settings
	st.PreprocessCmd = "echo bad-pp >&2; exit 2"
	if err := ctrl.SaveSettings(st); err != nil {
		t.Fatalf("SaveSettings(bad preprocess): %v", err)
	}
	time.Sleep(250 * time.Millisecond)
	profAfterBad, _ := os.ReadFile(paths.ProfilePath(sub.ID))
	if string(profAfterBad) != string(profGood) {
		t.Fatalf("expected previous profile preserved after failing preprocess, got %s", string(profAfterBad))
	}
	if !mgr.IsRunning() {
		t.Fatal("expected core still running after failing preprocess")
	}
}
