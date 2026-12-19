package core

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"boxarchive/internal/config"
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
		return
	case "check":
		cfg := flagVal("-c")
		data, err := os.ReadFile(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			fmt.Fprintln(os.Stderr, "invalid json:", err)
			os.Exit(1)
		}
		if bad, _ := m["invalid_check"].(bool); bad {
			fmt.Fprintln(os.Stderr, "FATAL[0000] decode config: invalid outbound")
			os.Exit(1)
		}
		return
	case "run":
		cfg := flagVal("-c")
		data, err := os.ReadFile(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		if fail, _ := m["fail_run"].(bool); fail {
			fmt.Fprintln(os.Stderr, "ERROR[0000] start inbound: address already in use")
			os.Exit(1)
		}
		fmt.Println("INFO[0000] sing-box started")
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

func TestResolveBinaryAndCheck(t *testing.T) {
	bin := buildFakeSingBox(t)
	exeDir := filepath.Dir(bin)

	got, err := ResolveBinary("", exeDir)
	if err != nil {
		t.Fatalf("ResolveBinary colocated: %v", err)
	}
	if got != bin {
		t.Fatalf("ResolveBinary = %q, want %q", got, bin)
	}

	ver, err := CheckVersion(context.Background(), bin)
	if err != nil || !strings.Contains(ver, "1.11.0-test") {
		t.Fatalf("CheckVersion = %q, err=%v", ver, err)
	}

	tmp := t.TempDir()
	goodCfg := filepath.Join(tmp, "good.json")
	badCfg := filepath.Join(tmp, "bad.json")
	nonJSON := filepath.Join(tmp, "html.json")

	_ = os.WriteFile(goodCfg, []byte(`{"inbounds":[]}`), 0o600)
	_ = os.WriteFile(badCfg, []byte(`{"invalid_check":true}`), 0o600)
	_ = os.WriteFile(nonJSON, []byte(`<html>error</html>`), 0o600)

	if err := ValidateConfig(context.Background(), bin, goodCfg); err != nil {
		t.Fatalf("ValidateConfig(good): %v", err)
	}
	if err := ValidateConfig(context.Background(), bin, badCfg); err == nil {
		t.Fatal("expected check error on invalid_check")
	}
	if err := ValidateConfig(context.Background(), bin, nonJSON); err == nil {
		t.Fatal("expected json error on HTML content")
	}
}

func TestManagerStartStopReloadRollback(t *testing.T) {
	bin := buildFakeSingBox(t)
	dir := t.TempDir()
	workDir := filepath.Join(dir, "work")
	cfgPath := filepath.Join(dir, "profile.json")
	bakPath := filepath.Join(dir, "profile.bak.json")

	goodJSON := `{"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":7890}]}`
	badRunJSON := `{"fail_run":true,"inbounds":[]}`

	if err := os.WriteFile(cfgPath, []byte(goodJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bakPath, []byte(goodJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(WithHealthWindow(200 * time.Millisecond))
	if err := mgr.Start(bin, cfgPath, workDir); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !mgr.IsRunning() {
		t.Fatal("expected manager running")
	}

	// Replace profile with one that passes `check` but fails at `run`, then reload.
	if err := os.WriteFile(cfgPath, []byte(badRunJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	err := mgr.Reload(bin, cfgPath, bakPath, workDir)
	var rbErr *RollbackError
	if !errors.As(err, &rbErr) || rbErr.RollbackErr != nil {
		t.Fatalf("expected clean RollbackError, got %v", err)
	}
	if !mgr.IsRunning() {
		t.Fatal("expected previous good config running after rollback")
	}
	restored, _ := os.ReadFile(cfgPath)
	if string(restored) != goodJSON {
		t.Fatalf("expected profile rolled back to %q, got %q", goodJSON, string(restored))
	}

	if err := mgr.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if mgr.IsRunning() {
		t.Fatal("expected stopped")
	}
}

func TestManagerLogRingCapTruncationAndClear(t *testing.T) {
	mgr := NewManager()

	longMsg := strings.Repeat("x", maxLogLineBytes+100)
	mgr.AppendAppLog("info", longMsg)
	logs := mgr.Logs()
	if len(logs) != 1 || len(logs[0].Message) != maxLogLineBytes || !strings.HasSuffix(logs[0].Message, "...") {
		t.Fatalf("expected truncated log message <= %d bytes, got len=%d", maxLogLineBytes, len(logs[0].Message))
	}

	for i := range maxLogEntries + 50 {
		mgr.AppendAppLog("info", strings.Repeat("a", 8)+string(rune('0'+i%10)))
	}
	seq, count := mgr.LogMeta()
	if count != maxLogEntries {
		t.Fatalf("LogMeta count = %d, want %d", count, maxLogEntries)
	}
	if seq != uint64(maxLogEntries+51) {
		t.Fatalf("LogMeta seq = %d, want %d", seq, maxLogEntries+51)
	}

	all := mgr.Logs()
	for i := 1; i < len(all); i++ {
		if all[i].Seq != all[i-1].Seq+1 {
			t.Fatalf("non-monotonic Seq at %d: %d -> %d", i, all[i-1].Seq, all[i].Seq)
		}
	}

	mgr.ClearLogs()
	seq2, count2 := mgr.LogMeta()
	if count2 != 0 || seq2 <= seq || len(mgr.Logs()) != 0 {
		t.Fatalf("ClearLogs failed: seq=%d count=%d len=%d", seq2, count2, len(mgr.Logs()))
	}
}

func TestResolveActiveBinaryAndReloadBinary(t *testing.T) {
	binGood := buildFakeSingBox(t)

	// Build a second fake sing-box binary that fails on `run`.
	failDir := t.TempDir()
	failSrc := filepath.Join(failDir, "main.go")
	failCode := `package main
import ("fmt"; "os")
func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("sing-box version 1.12.0-broken")
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "check" {
		return
	}
	fmt.Fprintln(os.Stderr, "boom")
	os.Exit(1)
}
`
	if err := os.WriteFile(failSrc, []byte(failCode), 0o600); err != nil {
		t.Fatal(err)
	}
	binBad := filepath.Join(failDir, config.CoreBinaryName())
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	if out, err := exec.Command(goBin, "build", "-o", binBad, failSrc).CombinedOutput(); err != nil {
		t.Fatalf("build broken fake sing-box: %v\n%s", err, string(out))
	}

	paths := config.NewPaths(filepath.Join(t.TempDir(), "data"))
	managedTag := "v1.11.0-test"
	managedPath := paths.CoreBinaryPath(managedTag)
	if err := os.MkdirAll(filepath.Dir(managedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(binGood)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(managedPath, data, 0o755); err != nil {
		t.Fatal(err)
	}

	st := config.AppState{
		ActiveCoreID: "core-1",
		Settings:     config.Settings{SingBoxPath: binBad},
		ManagedCores: []config.ManagedCore{
			{ID: "core-1", Name: managedTag, Tag: managedTag, Source: config.CoreSourceDownload},
		},
	}

	// Active managed core overrides Settings.SingBoxPath.
	got, err := ResolveActiveBinary(st, paths)
	if err != nil || got != managedPath {
		t.Fatalf("ResolveActiveBinary(active) = (%q, %v), want %q", got, err, managedPath)
	}

	// Missing active managed core returns error cleanly.
	stMissing := st
	stMissing.ActiveCoreID = "missing"
	if _, err := ResolveActiveBinary(stMissing, paths); err == nil {
		t.Fatal("expected error for missing active core ID")
	}

	// Empty ActiveCoreID falls back to Settings.SingBoxPath.
	stFallback := st
	stFallback.ActiveCoreID = ""
	gotFallback, err := ResolveActiveBinary(stFallback, paths)
	if err != nil || gotFallback != binBad {
		t.Fatalf("ResolveActiveBinary(fallback) = (%q, %v), want %q", gotFallback, err, binBad)
	}

	// ReloadBinary rolls back cleanly to previous working binary when new binary fails.
	cfgPath := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(cfgPath, []byte(`{"inbounds":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(WithHealthWindow(200 * time.Millisecond))
	t.Cleanup(func() { _ = mgr.Stop() })

	if err := mgr.Start(binGood, cfgPath, paths.WorkDir()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	err = mgr.ReloadBinary(binBad, binGood, cfgPath, paths.WorkDir())
	var rbErr *RollbackError
	if !errors.As(err, &rbErr) || rbErr.RollbackErr != nil {
		t.Fatalf("expected clean RollbackError on ReloadBinary, got %v", err)
	}
	if !mgr.IsRunning() || mgr.Snapshot().BinaryPath != binGood {
		t.Fatalf("expected rollback to binGood, running=%v bin=%q", mgr.IsRunning(), mgr.Snapshot().BinaryPath)
	}
}

func TestReadPipeParsesANSITimestampAndLevel(t *testing.T) {
	mgr := NewManager()
	raw := "+0800 2026-12-19 20:16:24 \x1b[36mINFO\x1b[0m [\x1b[38;5;225m4203691985\x1b[0m 271ms] outbound/vless: outbound connection to error.example.com:443\n"
	var seen string
	var wg sync.WaitGroup
	wg.Add(1)
	mgr.readPipe(&wg, io.NopCloser(strings.NewReader(raw)), "warn", func(s string) { seen = s })
	wg.Wait()

	logs := mgr.Logs()
	if len(logs) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(logs))
	}
	e := logs[0]
	if e.Level != "info" {
		t.Fatalf("Level = %q, want info (must not misclassify domain containing 'error')", e.Level)
	}
	wantMsg := "INFO [4203691985 271ms] outbound/vless: outbound connection to error.example.com:443"
	if e.Message != wantMsg || seen != wantMsg {
		t.Fatalf("Message = %q, onLine = %q, want %q", e.Message, seen, wantMsg)
	}
	if len(e.Spans) == 0 {
		t.Fatal("expected parsed ANSI spans preserved on LogEntry")
	}
	for _, sp := range e.Spans {
		if sp.HasFG && ContrastOnWhite(sp.FG) < minLogContrastOnWhite {
			t.Fatalf("span %q contrast %.2f < %.2f", sp.Text, ContrastOnWhite(sp.FG), minLogContrastOnWhite)
		}
	}
}
