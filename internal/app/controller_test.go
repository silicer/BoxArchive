package app

import (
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
