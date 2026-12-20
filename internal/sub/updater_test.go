package sub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"boxarchive/internal/config"
	"boxarchive/internal/core"
)

func buildFakeSingBox(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	code := `package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println("sing-box version 1.11.0-test")
	case "check":
		cfg := flagVal("-c")
		data, err := os.ReadFile(cfg)
		if err != nil {
			os.Exit(1)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			fmt.Fprintln(os.Stderr, "invalid json")
			os.Exit(1)
		}
		if bad, _ := m["invalid_check"].(bool); bad {
			fmt.Fprintln(os.Stderr, "FATAL[0000] check failed: invalid outbound")
			os.Exit(1)
		}
	case "run":
		cfg := flagVal("-c")
		data, _ := os.ReadFile(cfg)
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		if fail, _ := m["fail_run"].(bool); fail {
			fmt.Fprintln(os.Stderr, "ERROR[0000] bind failed")
			os.Exit(1)
		}
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
		select {
		case <-sig:
			os.Exit(0)
		case <-time.After(30 * time.Second):
			os.Exit(0)
		}
	}
}

func flagVal(name string) string {
	for i := 0; i < len(os.Args)-1; i++ {
		if os.Args[i] == name {
			return os.Args[i+1]
		}
	}
	return ""
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "sing-box")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	cmd := exec.Command(goBin, "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake sing-box: %v\n%s", err, string(out))
	}
	return bin
}

func TestParseUserInfo(t *testing.T) {
	info := ParseUserInfo("upload=1048576; download=2097152; total=10737418240; expire=1767225600")
	if !info.Present || info.Upload != 1048576 || info.Download != 2097152 || info.Total != 10737418240 || info.Expire != 1767225600 {
		t.Fatalf("unexpected parsed userinfo: %+v", info)
	}
	summary := FormatUserInfoSummary(info)
	if summary == "" {
		t.Fatal("expected non-empty summary")
	}
	empty := ParseUserInfo("")
	if empty.Present {
		t.Fatal("expected Present=false for empty header")
	}
}

func TestUpdaterValidationUnchangedAndRollback(t *testing.T) {
	bin := buildFakeSingBox(t)
	dir := t.TempDir()
	paths := config.NewPaths(filepath.Join(dir, "data"))
	store, err := config.OpenStore(paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSettings(config.Settings{
		SingBoxPath:      bin,
		DefaultUserAgent: "BoxArchiveTest/1.0",
	}); err != nil {
		t.Fatal(err)
	}

	var mode atomic.Int32 // 0=valid1, 1=invalid_check, 2=fail_run
	var gotUA atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA.Store(r.UserAgent())
		w.Header().Set("Subscription-Userinfo", "upload=100; download=200; total=1000; expire=1798761600")
		switch mode.Load() {
		case 0:
			_, _ = w.Write([]byte(`{"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":7890}]}`))
		case 1:
			_, _ = w.Write([]byte(`{"invalid_check":true}`))
		case 2:
			_, _ = w.Write([]byte(`{"fail_run":true,"inbounds":[]}`))
		}
	}))
	defer srv.Close()

	sub1, err := store.UpsertSubscription(config.Subscription{
		Name:          "NodeA",
		URL:           srv.URL,
		AutoUpdate:    true,
		IntervalHours: 12,
		ProxyMode:     config.ProxyModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}

	mgr := core.NewManager(core.WithHealthWindow(200 * time.Millisecond))
	defer mgr.Stop()

	var reloadCalls int
	updater := NewUpdater(store, ReloadHooks{
		IsActiveRunning: mgr.IsRunning,
		ReloadActive: func(profilePath, backupPath string) error {
			reloadCalls++
			return mgr.Reload(bin, profilePath, backupPath, paths.WorkDir())
		},
	})

	// 1. Initial valid fetch.
	res1 := updater.Update(context.Background(), sub1.ID)
	if res1.Err != nil || !res1.Changed {
		t.Fatalf("expected valid changed update, got %+v", res1)
	}
	if ua, _ := gotUA.Load().(string); ua != "BoxArchiveTest/1.0" {
		t.Fatalf("User-Agent = %q, want BoxArchiveTest/1.0", ua)
	}
	savedSub, _ := store.GetSubscription(sub1.ID)
	if !savedSub.UserInfo.Present || savedSub.UserInfo.Total != 1000 {
		t.Fatalf("expected persisted UserInfo, got %+v", savedSub.UserInfo)
	}

	// Start core on valid config.
	if err := mgr.Start(bin, paths.ProfilePath(sub1.ID), paths.WorkDir()); err != nil {
		t.Fatalf("mgr.Start: %v", err)
	}

	// 2. Identical content skips reload.
	res2 := updater.Update(context.Background(), sub1.ID)
	if res2.Err != nil || res2.Changed || res2.Reloaded || reloadCalls != 0 {
		t.Fatalf("expected unchanged skip reload, got %+v reloadCalls=%d", res2, reloadCalls)
	}

	// 3. Invalid sing-box check is rejected, preserving old config and keeping core running without reload.
	mode.Store(1)
	res3 := updater.Update(context.Background(), sub1.ID)
	if res3.Err == nil || reloadCalls != 0 {
		t.Fatalf("expected check error without reload, got %+v reloadCalls=%d", res3, reloadCalls)
	}
	cfgAfterBadCheck, _ := os.ReadFile(paths.ProfilePath(sub1.ID))
	if string(cfgAfterBadCheck) != `{"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":7890}]}` {
		t.Fatalf("old config was unexpectedly overwritten: %s", string(cfgAfterBadCheck))
	}

	// 4. Config passes check but fails at runtime -> triggers reload & automatic rollback to previous valid config.
	mode.Store(2)
	res4 := updater.Update(context.Background(), sub1.ID)
	if res4.Err == nil || !res4.RolledBack || reloadCalls != 1 {
		t.Fatalf("expected rollback error, got %+v reloadCalls=%d", res4, reloadCalls)
	}
	if !mgr.IsRunning() {
		t.Fatal("expected core still running on rolled-back config")
	}
	cfgAfterRollback, _ := os.ReadFile(paths.ProfilePath(sub1.ID))
	if string(cfgAfterRollback) != `{"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":7890}]}` {
		t.Fatalf("expected rolled-back config on disk, got %s", string(cfgAfterRollback))
	}
}

func TestUpdaterPreprocessRawCacheAndReprocess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based preprocess test runs on unix")
	}
	bin := buildFakeSingBox(t)
	dir := t.TempDir()
	paths := config.NewPaths(filepath.Join(dir, "data"))
	store, err := config.OpenStore(paths)
	if err != nil {
		t.Fatal(err)
	}
	// Global command converts non-JSON raw text into valid sing-box JSON.
	if err := store.UpdateSettings(config.Settings{
		SingBoxPath:   bin,
		PreprocessCmd: `printf '{"converted":"%s","inbounds":[]}' "$(cat)"`,
	}); err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("raw-token-v1"))
	}))
	defer srv.Close()

	sub1, err := store.UpsertSubscription(config.Subscription{
		Name:      "ConvertSub",
		URL:       srv.URL,
		ProxyMode: config.ProxyModeDirect,
	})
	if err != nil {
		t.Fatal(err)
	}

	updater := NewUpdater(store, ReloadHooks{})
	res1 := updater.Update(context.Background(), sub1.ID)
	if res1.Err != nil || !res1.Changed {
		t.Fatalf("initial preprocessed update failed: %+v", res1)
	}
	rawBytes, err := os.ReadFile(paths.RawProfilePath(sub1.ID))
	if err != nil || string(rawBytes) != "raw-token-v1" {
		t.Fatalf("expected raw cached payload, got %q err=%v", string(rawBytes), err)
	}
	prof1, _ := os.ReadFile(paths.ProfilePath(sub1.ID))
	if string(prof1) != `{"converted":"raw-token-v1","inbounds":[]}` {
		t.Fatalf("unexpected preprocessed profile: %s", string(prof1))
	}

	// Change preprocess command and reprocess locally without hitting HTTP server again.
	st := store.Snapshot().Settings
	st.PreprocessCmd = `printf '{"converted_v2":"%s","inbounds":[]}' "$(cat)"`
	if err := store.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}
	res2 := updater.ReprocessSaved(context.Background(), sub1.ID)
	if res2.Err != nil || !res2.Changed {
		t.Fatalf("ReprocessSaved failed: %+v", res2)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected no extra HTTP request during ReprocessSaved, hits=%d", got)
	}
	prof2, _ := os.ReadFile(paths.ProfilePath(sub1.ID))
	if string(prof2) != `{"converted_v2":"raw-token-v1","inbounds":[]}` {
		t.Fatalf("unexpected reprocessed profile: %s", string(prof2))
	}

	// Failing preprocess preserves previous profile.json cleanly.
	st.PreprocessCmd = "echo bad-pp >&2; exit 1"
	if err := store.UpdateSettings(st); err != nil {
		t.Fatal(err)
	}
	res3 := updater.ReprocessSaved(context.Background(), sub1.ID)
	if res3.Err == nil {
		t.Fatal("expected error from failing preprocess command")
	}
	prof3, _ := os.ReadFile(paths.ProfilePath(sub1.ID))
	if string(prof3) != string(prof2) {
		t.Fatalf("profile.json must remain intact on preprocess failure, got %s", string(prof3))
	}
}
