package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolvePathsPortableAndGoRun(t *testing.T) {
	t.Run("env override wins", func(t *testing.T) {
		p, err := resolvePathsWith("/tmp/custom-box-data", "/opt/box/box-archive", "/tmp", "/home/user")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := p.DataDir(), "/tmp/custom-box-data"; got != want {
			t.Fatalf("DataDir = %q, want %q", got, want)
		}
	})

	t.Run("portable exe dir", func(t *testing.T) {
		p, err := resolvePathsWith("", "/opt/box/box-archive", "/tmp", "/home/user")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := p.DataDir(), filepath.Join("/opt/box", "data"); got != want {
			t.Fatalf("DataDir = %q, want %q", got, want)
		}
		if got, want := p.ExeDir(), "/opt/box"; got != want {
			t.Fatalf("ExeDir = %q, want %q", got, want)
		}
	})

	t.Run("go run binary falls back to cwd data", func(t *testing.T) {
		p, err := resolvePathsWith("", "/tmp/go-build123456/b001/exe/main", "/tmp", "/work/repo")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := p.DataDir(), filepath.Join("/work/repo", "data"); got != want {
			t.Fatalf("DataDir = %q, want %q", got, want)
		}
	})
}

func TestStoreCRUDAndValidation(t *testing.T) {
	dir := t.TempDir()
	paths := NewPaths(filepath.Join(dir, "data"))
	st, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	if _, err := os.Stat(paths.StateFile()); err != nil {
		t.Fatalf("expected state.json to exist: %v", err)
	}

	// Reject invalid inputs.
	if _, err := st.UpsertSubscription(Subscription{Name: "", URL: "https://example.com"}); err == nil {
		t.Fatal("expected error for empty name")
	}
	if _, err := st.UpsertSubscription(Subscription{Name: "Bad", URL: "ftp://example.com"}); err == nil {
		t.Fatal("expected error for non-http scheme")
	}
	if _, err := st.UpsertSubscription(Subscription{
		Name:          "BadInterval",
		URL:           "https://example.com/sub",
		AutoUpdate:    true,
		IntervalHours: 0,
		ProxyMode:     ProxyModeDirect,
	}); err == nil {
		t.Fatal("expected error for 0 interval with autoupdate")
	}
	if _, err := st.UpsertSubscription(Subscription{
		Name:      "BadProxy",
		URL:       "https://example.com/sub",
		ProxyMode: ProxyModeCustom,
		ProxyURL:  "invalid",
	}); err == nil {
		t.Fatal("expected error for invalid custom proxy")
	}

	sub1, err := st.UpsertSubscription(Subscription{
		Name:          "Main",
		URL:           "https://example.com/sub1",
		AutoUpdate:    true,
		IntervalHours: 12,
		ProxyMode:     ProxyModeDirect,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}
	if sub1.ID == "" {
		t.Fatal("expected generated ID")
	}

	snap := st.Snapshot()
	if snap.ActiveSubID != sub1.ID {
		t.Fatalf("ActiveSubID = %q, want %q", snap.ActiveSubID, sub1.ID)
	}

	// Update settings with invalid manual port fails cleanly.
	if err := st.UpdateSettings(Settings{SysProxyManual: true, SysProxyHost: "127.0.0.1", SysProxyPort: 70000}); err == nil {
		t.Fatal("expected port validation error")
	}
	if err := st.UpdateSettings(Settings{
		DefaultUserAgent: "my-agent",
		GlobalProxyURL:   "socks5://127.0.0.1:1080",
		SysProxyManual:   true,
		SysProxyHost:     "127.0.0.1",
		SysProxyPort:     7891,
		ReduceMotion:     true,
	}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	// Re-open from disk to verify persistence.
	st2, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("re-open Store: %v", err)
	}
	snap2 := st2.Snapshot()
	if len(snap2.Subscriptions) != 1 || snap2.Subscriptions[0].Name != "Main" {
		t.Fatalf("unexpected persisted subs: %+v", snap2.Subscriptions)
	}
	if !snap2.Settings.ReduceMotion || snap2.Settings.SysProxyPort != 7891 {
		t.Fatalf("unexpected persisted settings: %+v", snap2.Settings)
	}

	// Delete cleans up.
	if err := os.WriteFile(paths.ProfilePath(sub1.ID), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st2.DeleteSubscription(sub1.ID); err != nil {
		t.Fatalf("DeleteSubscription: %v", err)
	}
	if _, err := os.Stat(paths.ProfilePath(sub1.ID)); !os.IsNotExist(err) {
		t.Fatalf("expected profile file removed, got err=%v", err)
	}
}

func TestManagedCoresSettingsAndPathSanitization(t *testing.T) {
	paths := NewPaths(filepath.Join(t.TempDir(), "data"))
	st, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	// GPU hardware acceleration defaults ON (DisableGPU == false).
	snap := st.Snapshot()
	if snap.Settings.DisableGPU {
		t.Fatal("expected DisableGPU default false")
	}
	if snap.Settings.CoreProxyMode != CoreProxyInherit {
		t.Fatalf("CoreProxyMode = %q, want %q", snap.Settings.CoreProxyMode, CoreProxyInherit)
	}

	// CoresDir created and tag sanitization prevents traversal.
	if _, err := os.Stat(paths.CoresDir()); err != nil {
		t.Fatalf("expected CoresDir created: %v", err)
	}
	escaped := paths.CoreBinaryPath("../evil/v1.11.4")
	if filepath.Dir(filepath.Dir(escaped)) != paths.CoresDir() {
		t.Fatalf("CoreBinaryPath escaped CoresDir: %q", escaped)
	}
	if got := filepath.Base(paths.CoreDir("..")); got != "core" {
		t.Fatalf("sanitizeCoreTag(..) = %q, want core", got)
	}

	// Validate GitHubMirrorURL and CoreProxyMode.
	if err := st.UpdateSettings(Settings{GitHubMirrorURL: "ftp://bad"}); err == nil {
		t.Fatal("expected mirror URL validation error")
	}
	if err := st.UpdateSettings(Settings{CoreProxyMode: "unknown"}); err == nil {
		t.Fatal("expected core proxy mode validation error")
	}
	if err := st.UpdateSettings(Settings{
		DisableGPU:            true,
		CoreProxyMode:         CoreProxyActive,
		GitHubMirrorURL:       "https://gh-proxy.example/",
		CoreIncludePreRelease: true,
	}); err != nil {
		t.Fatalf("UpdateSettings valid core prefs: %v", err)
	}

	// ManagedCore CRUD + dedup + portable path resolution + SetActiveCore.
	dl1, err := st.UpsertCore(ManagedCore{
		Name:    "v1.11.4",
		Version: "sing-box version 1.11.4",
		Tag:     "v1.11.4",
		Source:  CoreSourceDownload,
	})
	if err != nil {
		t.Fatalf("UpsertCore download: %v", err)
	}
	dl1Dup, err := st.UpsertCore(ManagedCore{
		Name:    "v1.11.4",
		Version: "sing-box version 1.11.4-updated",
		Tag:     "v1.11.4",
		Source:  CoreSourceDownload,
	})
	if err != nil {
		t.Fatalf("UpsertCore download dedup: %v", err)
	}
	if dl1Dup.ID != dl1.ID {
		t.Fatalf("expected download dedup ID %q, got %q", dl1.ID, dl1Dup.ID)
	}
	if got := ResolveManagedCorePath(paths, dl1Dup); got != paths.CoreBinaryPath("v1.11.4") {
		t.Fatalf("ResolveManagedCorePath(download) = %q, want %q", got, paths.CoreBinaryPath("v1.11.4"))
	}

	impPath := filepath.Join(t.TempDir(), "custom-sing-box")
	imp, err := st.UpsertCore(ManagedCore{
		Name:    "Local Custom",
		Version: "sing-box version 1.12.0",
		Source:  CoreSourceImport,
		Path:    impPath,
	})
	if err != nil {
		t.Fatalf("UpsertCore import: %v", err)
	}
	if got := ResolveManagedCorePath(paths, imp); got != filepath.Clean(impPath) {
		t.Fatalf("ResolveManagedCorePath(import) = %q, want %q", got, filepath.Clean(impPath))
	}

	if err := st.SetActiveCore(dl1.ID); err != nil {
		t.Fatalf("SetActiveCore: %v", err)
	}
	if active, ok := st.ActiveCore(); !ok || active.ID != dl1.ID {
		t.Fatalf("ActiveCore = (%+v, %v), want %q", active, ok, dl1.ID)
	}

	// Re-open store to verify persistence.
	st2, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("re-open store: %v", err)
	}
	snap2 := st2.Snapshot()
	if !snap2.Settings.DisableGPU || !snap2.Settings.CoreIncludePreRelease || snap2.Settings.CoreProxyMode != CoreProxyActive {
		t.Fatalf("unexpected persisted settings: %+v", snap2.Settings)
	}
	if len(snap2.ManagedCores) != 2 || snap2.ActiveCoreID != dl1.ID {
		t.Fatalf("unexpected persisted cores: active=%q len=%d", snap2.ActiveCoreID, len(snap2.ManagedCores))
	}

	// Delete active core clears ActiveCoreID.
	deleted, err := st2.DeleteCore(dl1.ID)
	if err != nil || deleted.Tag != "v1.11.4" {
		t.Fatalf("DeleteCore = (%+v, %v)", deleted, err)
	}
	if st2.Snapshot().ActiveCoreID != "" {
		t.Fatalf("expected ActiveCoreID cleared after delete, got %q", st2.Snapshot().ActiveCoreID)
	}
	if err := st2.SetActiveCore("nonexistent"); err == nil {
		t.Fatal("expected error setting nonexistent ActiveCoreID")
	}
}

func TestDelayTestSettingsAndPreExitState(t *testing.T) {
	paths := NewPaths(filepath.Join(t.TempDir(), "data"))
	st, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	// RuntimeConfigPath stays under work/ and sanitizes traversal.
	rp := paths.RuntimeConfigPath("../bad/sub")
	if filepath.Dir(rp) != paths.WorkDir() {
		t.Fatalf("RuntimeConfigPath escaped WorkDir: %q", rp)
	}

	snap := st.Snapshot()
	if snap.Settings.DelayTestURL != DefaultDelayTestURL {
		t.Fatalf("DelayTestURL = %q, want %q", snap.Settings.DelayTestURL, DefaultDelayTestURL)
	}
	if snap.Settings.DelayTestTimeoutMs != DefaultDelayTestTimeout {
		t.Fatalf("DelayTestTimeoutMs = %d, want %d", snap.Settings.DelayTestTimeoutMs, DefaultDelayTestTimeout)
	}

	if err := st.UpdateSettings(Settings{DelayTestURL: "ftp://bad"}); err == nil {
		t.Fatal("expected DelayTestURL validation error")
	}
	if err := st.UpdateSettings(Settings{DelayTestTimeoutMs: 100}); err == nil {
		t.Fatal("expected DelayTestTimeoutMs low bound error")
	}
	if err := st.UpdateSettings(Settings{DelayTestTimeoutMs: 60000}); err == nil {
		t.Fatal("expected DelayTestTimeoutMs high bound error")
	}

	if err := st.UpdateSettings(Settings{
		DelayTestURL:       "https://cp.cloudflare.com/generate_204",
		DelayTestTimeoutMs: 3500,
	}); err != nil {
		t.Fatalf("UpdateSettings valid delay test: %v", err)
	}
	if err := st.SetLastCoreRunning(true); err != nil {
		t.Fatalf("SetLastCoreRunning: %v", err)
	}
	if err := st.SetLastSysProxyEnabled(true); err != nil {
		t.Fatalf("SetLastSysProxyEnabled: %v", err)
	}

	st2, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("re-open Store: %v", err)
	}
	snap2 := st2.Snapshot()
	if snap2.Settings.DelayTestURL != "https://cp.cloudflare.com/generate_204" || snap2.Settings.DelayTestTimeoutMs != 3500 {
		t.Fatalf("unexpected persisted delay test settings: %+v", snap2.Settings)
	}
	if !snap2.LastCoreRunning || !snap2.LastSysProxyEnabled {
		t.Fatalf("expected pre-exit flags persisted, got running=%v sysproxy=%v", snap2.LastCoreRunning, snap2.LastSysProxyEnabled)
	}

	if err := st2.SetLastCoreRunning(false); err != nil {
		t.Fatal(err)
	}
	if err := st2.SetLastSysProxyEnabled(false); err != nil {
		t.Fatal(err)
	}
	snap3 := st2.Snapshot()
	if snap3.LastCoreRunning || snap3.LastSysProxyEnabled {
		t.Fatalf("expected cleared flags, got %+v", snap3)
	}
}

func TestPreprocessMixedOverrideAndCleanup(t *testing.T) {
	paths := NewPaths(filepath.Join(t.TempDir(), "data"))
	st, err := OpenStore(paths)
	if err != nil {
		t.Fatal(err)
	}

	if got := st.Snapshot().Settings.MixedListenPort; got != DefaultMixedListenPort {
		t.Fatalf("default MixedListenPort = %d, want %d", got, DefaultMixedListenPort)
	}
	if err := st.UpdateSettings(Settings{OverrideMixedPort: true, MixedListenPort: 70000}); err == nil {
		t.Fatal("expected MixedListenPort out-of-range error")
	}
	if err := st.UpdateSettings(Settings{OverrideMixedPort: true, MixedListenPort: 0}); err == nil {
		t.Fatal("expected MixedListenPort zero error when enabled")
	}
	if err := st.UpdateSettings(Settings{
		PreprocessCmd:     "  jq '.'  ",
		OverrideMixedPort: true,
		MixedListenPort:   10808,
		MixedAllowLAN:     true,
	}); err != nil {
		t.Fatalf("UpdateSettings valid preprocess + mixed: %v", err)
	}

	if _, err := st.UpsertSubscription(Subscription{
		Name:           "BadPP",
		URL:            "https://example.com/sub",
		PreprocessMode: PreprocessModeCustom,
		PreprocessCmd:  "   ",
	}); err == nil {
		t.Fatal("expected error for empty custom preprocess command")
	}
	sub, err := st.UpsertSubscription(Subscription{
		Name:           "GoodSub",
		URL:            "https://example.com/sub",
		PreprocessMode: PreprocessModeCustom,
		PreprocessCmd:  "  python3 patch.py  ",
	})
	if err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}
	settings := st.Snapshot().Settings
	if got := ResolvePreprocessCmd(sub, settings); got != "python3 patch.py" {
		t.Fatalf("ResolvePreprocessCmd(custom) = %q", got)
	}
	subInherit := sub
	subInherit.PreprocessMode = PreprocessModeInherit
	if got := ResolvePreprocessCmd(subInherit, settings); got != "jq '.'" {
		t.Fatalf("ResolvePreprocessCmd(inherit) = %q", got)
	}
	subDisabled := sub
	subDisabled.PreprocessMode = PreprocessModeDisabled
	if got := ResolvePreprocessCmd(subDisabled, settings); got != "" {
		t.Fatalf("ResolvePreprocessCmd(disabled) = %q", got)
	}

	// Verify RawProfilePath and cleanup on delete.
	rawPath := paths.RawProfilePath(sub.ID)
	rtPath := paths.RuntimeConfigPath(sub.ID)
	if filepath.Dir(rawPath) != paths.ProfilesDir() {
		t.Fatalf("RawProfilePath dir = %q, want %q", filepath.Dir(rawPath), paths.ProfilesDir())
	}
	_ = os.WriteFile(rawPath, []byte("raw"), 0o600)
	_ = os.WriteFile(rtPath, []byte("{}"), 0o600)
	if err := st.DeleteSubscription(sub.ID); err != nil {
		t.Fatalf("DeleteSubscription: %v", err)
	}
	if _, err := os.Stat(rawPath); !os.IsNotExist(err) {
		t.Fatalf("expected raw profile removed, err=%v", err)
	}
	if _, err := os.Stat(rtPath); !os.IsNotExist(err) {
		t.Fatalf("expected runtime config removed, err=%v", err)
	}
}
