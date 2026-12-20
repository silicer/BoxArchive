package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRunPreprocessTransformEnvErrorsAndTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based preprocess tests run on unix")
	}
	workDir := filepath.Join(t.TempDir(), "data")

	t.Run("stdin to stdout with workdir and env vars", func(t *testing.T) {
		script := filepath.Join(workDir, "patch.sh")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := `#!/bin/sh
cat > /dev/null
printf '{"cwd":"%s","data":"%s","id":"%s","name":"%s","prof":"%s"}' \
  "$(pwd)" "$BOXARCHIVE_DATA_DIR" "$BOXARCHIVE_SUB_ID" "$BOXARCHIVE_SUB_NAME" "$BOXARCHIVE_PROFILE_PATH"
`
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := RunPreprocess(context.Background(), "sh patch.sh", []byte(`{"in":1}`), PreprocessContext{
			WorkDir:     workDir,
			SubID:       "sub-1",
			SubName:     "Main",
			ProfilePath: "/tmp/p.json",
		})
		if err != nil {
			t.Fatalf("RunPreprocess: %v", err)
		}
		var out map[string]string
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("invalid json output %q: %v", string(res.Output), err)
		}
		if out["data"] != workDir || out["id"] != "sub-1" || out["name"] != "Main" || out["prof"] != "/tmp/p.json" {
			t.Fatalf("unexpected env capture: %+v", out)
		}
	})

	t.Run("non-zero exit captures stderr", func(t *testing.T) {
		_, err := RunPreprocess(context.Background(), "echo boom >&2; exit 2", []byte("x"), PreprocessContext{WorkDir: workDir})
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected stderr error containing 'boom', got %v", err)
		}
	})

	t.Run("empty stdout rejected", func(t *testing.T) {
		_, err := RunPreprocess(context.Background(), "cat >/dev/null", []byte("x"), PreprocessContext{WorkDir: workDir})
		if err == nil || !strings.Contains(err.Error(), "stdout") {
			t.Fatalf("expected empty stdout error, got %v", err)
		}
	})

	t.Run("timeout terminates process group cleanly", func(t *testing.T) {
		start := time.Now()
		_, err := runPreprocessWithTimeout(context.Background(), "sleep 30", []byte("x"), PreprocessContext{WorkDir: workDir}, 150*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "超时") {
			t.Fatalf("expected timeout error, got %v", err)
		}
		if time.Since(start) > 4*time.Second {
			t.Fatalf("timeout did not terminate promptly: %v", time.Since(start))
		}
	})
}

func TestPrepareRuntimeConfigWithMixedOverride(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(name, content string) string {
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

	t.Run("overrides first mixed inbound preserving tag and other fields", func(t *testing.T) {
		orig := `{"inbounds":[{"type":"tun","tag":"tun-in"},{"type":"mixed","tag":"custom-mixed","listen":"127.0.0.1","listen_port":7890,"users":[{"username":"u"}]}]}`
		prof := writeFile("m1.json", orig)
		rt := filepath.Join(dir, "rt1.json")

		if _, err := PrepareRuntimeConfigWithOptions(prof, rt, "sing-box version 1.13.9", RuntimeOptions{
			OverrideMixedPort: true,
			MixedListenPort:   10809,
			MixedAllowLAN:     true,
		}); err != nil {
			t.Fatalf("PrepareRuntimeConfigWithOptions: %v", err)
		}
		rawOrig, _ := os.ReadFile(prof)
		if string(rawOrig) != orig {
			t.Fatalf("profile file was modified: %s", string(rawOrig))
		}
		inbounds := readJSON(rt)["inbounds"].([]any)
		if len(inbounds) != 2 {
			t.Fatalf("expected 2 inbounds, got %d", len(inbounds))
		}
		mixed := inbounds[1].(map[string]any)
		if mixed["tag"] != "custom-mixed" || mixed["listen"] != "0.0.0.0" || mixed["listen_port"] != float64(10809) {
			t.Fatalf("unexpected overridden mixed inbound: %+v", mixed)
		}
		if _, ok := mixed["users"]; !ok {
			t.Fatalf("expected extra field 'users' preserved: %+v", mixed)
		}
	})

	t.Run("appends unique mixed inbound when absent without deprecated fields", func(t *testing.T) {
		prof := writeFile("m2.json", `{"inbounds":[{"type":"tun","tag":"boxarchive-mixed-in"}]}`)
		rt := filepath.Join(dir, "rt2.json")

		if _, err := PrepareRuntimeConfigWithOptions(prof, rt, "sing-box version 1.13.9", RuntimeOptions{
			OverrideMixedPort: true,
			MixedListenPort:   8899,
			MixedAllowLAN:     false,
		}); err != nil {
			t.Fatalf("PrepareRuntimeConfigWithOptions: %v", err)
		}
		inbounds := readJSON(rt)["inbounds"].([]any)
		if len(inbounds) != 2 {
			t.Fatalf("expected 2 inbounds, got %d", len(inbounds))
		}
		added := inbounds[1].(map[string]any)
		if added["type"] != "mixed" || added["tag"] != "boxarchive-mixed-in-2" || added["listen"] != "127.0.0.1" || added["listen_port"] != float64(8899) {
			t.Fatalf("unexpected added mixed inbound: %+v", added)
		}
		if _, bad := added["sniff"]; bad {
			t.Fatalf("deprecated sniff field must not be emitted: %+v", added)
		}
	})
}
