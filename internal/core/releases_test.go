package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"boxarchive/internal/config"
)

func makeTarGzWithScript(t *testing.T, innerPath, script string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	body := []byte(script)
	hdr := &tar.Header{
		Name: innerPath,
		Mode: 0o755,
		Size: int64(len(body)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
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

func makeZipWithScript(t *testing.T, innerPath, script string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{
		Name:   innerPath,
		Method: zip.Deflate,
	}
	hdr.SetMode(0o755)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(script)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestMatchPlatformAssetAndMirror(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "sing-box-1.11.4-windows-amd64-legacy-windows-7.zip", DownloadURL: "https://example/legacy.zip"},
		{Name: "sing-box-1.11.4-windows-amd64-fips.zip", DownloadURL: "https://example/fips.zip"},
		{Name: "sing-box-1.11.4-windows-amd64.zip", DownloadURL: "https://example/win.zip"},
		{Name: "sing-box-1.11.4-linux-amd64-musl.tar.gz", DownloadURL: "https://example/musl.tar.gz"},
		{Name: "sing-box-1.11.4-linux-amd64.tar.gz", DownloadURL: "https://example/linux.tar.gz"},
		{Name: "sing-box-1.11.4-darwin-arm64.tar.gz", DownloadURL: "https://example/mac.tar.gz"},
		{Name: "checksums.txt", DownloadURL: "https://example/checksums.txt"},
	}

	gotWin, csWin, ok := MatchPlatformAsset("v1.11.4", assets, "windows", "amd64")
	if !ok || gotWin.Name != "sing-box-1.11.4-windows-amd64.zip" || csWin != "https://example/checksums.txt" {
		t.Fatalf("windows match = (%+v, %q, %v)", gotWin, csWin, ok)
	}
	gotLinux, _, ok := MatchPlatformAsset("v1.11.4", assets, "linux", "amd64")
	if !ok || gotLinux.Name != "sing-box-1.11.4-linux-amd64.tar.gz" {
		t.Fatalf("linux match = (%+v, %v)", gotLinux, ok)
	}
	gotMac, _, ok := MatchPlatformAsset("v1.11.4", assets, "darwin", "arm64")
	if !ok || gotMac.Name != "sing-box-1.11.4-darwin-arm64.tar.gz" {
		t.Fatalf("darwin match = (%+v, %v)", gotMac, ok)
	}

	if got := ApplyGitHubMirror("https://gh-proxy.example", "https://github.com/a/b"); got != "https://gh-proxy.example/https://github.com/a/b" {
		t.Fatalf("ApplyGitHubMirror = %q", got)
	}
}

func TestFetchReleasesAndMirrorFallback(t *testing.T) {
	var mirrorHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/mirror/") {
			mirrorHits.Add(1)
			payload := []githubReleaseDTO{
				{
					TagName:     "v1.11.4",
					Name:        "1.11.4",
					PublishedAt: time.Now(),
					Assets: []githubAssetDTO{
						{
							Name:               "sing-box-1.11.4-linux-amd64.tar.gz",
							BrowserDownloadURL: "https://github.com/SagerNet/sing-box/releases/download/v1.11.4/sing-box-1.11.4-linux-amd64.tar.gz",
							Digest:             "sha256:" + strings.Repeat("a", 64),
							Size:               1234,
						},
					},
				},
				{
					TagName:     "v1.12.0-beta.1",
					Prerelease:  true,
					PublishedAt: time.Now(),
					Assets: []githubAssetDTO{
						{
							Name:               "sing-box-1.12.0-beta.1-linux-amd64.tar.gz",
							BrowserDownloadURL: "https://github.com/beta.tar.gz",
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(payload)
			return
		}
		http.Error(w, "blocked", http.StatusBadGateway)
	}))
	defer srv.Close()

	rc := &ReleaseClient{
		ReleasesAPIURL: srv.URL + "/api/releases",
		GOOS:           "linux",
		GOARCH:         "amd64",
	}

	stable, err := rc.FetchReleases(context.Background(), false, "", srv.URL+"/mirror/")
	if err != nil {
		t.Fatalf("FetchReleases stable fallback: %v", err)
	}
	if mirrorHits.Load() == 0 {
		t.Fatal("expected mirror fallback hit")
	}
	if len(stable) != 1 || stable[0].Tag != "v1.11.4" || stable[0].ExpectedSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("unexpected stable releases: %+v", stable)
	}

	withPre, err := rc.FetchReleases(context.Background(), true, "", srv.URL+"/mirror/")
	if err != nil || len(withPre) != 2 {
		t.Fatalf("FetchReleases with pre-release = (%d, %v), want 2", len(withPre), err)
	}
}

func TestDownloadAndInstallArchivesSHA256AndCancel(t *testing.T) {
	binName := config.CoreBinaryName()
	fakeScript := "#!/bin/sh\necho \"sing-box version 1.11.4\"\n"
	tgzData, tgzSHA := makeTarGzWithScript(t, "sing-box-1.11.4-linux-amd64/"+binName, fakeScript)
	zipData, zipSHA := makeZipWithScript(t, "sing-box-1.11.4-windows-amd64/"+binName, fakeScript)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.tar.gz":
			_, _ = w.Write(tgzData)
		case "/ok.zip":
			_, _ = w.Write(zipData)
		case "/checksums.txt":
			_, _ = w.Write([]byte(tgzSHA + "  sing-box-1.11.4-linux-amd64.tar.gz\n"))
		case "/slow.tar.gz":
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				_, _ = w.Write(tgzData[:10])
				fl.Flush()
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	paths := config.NewPaths(filepath.Join(t.TempDir(), "data"))
	rc := NewReleaseClient()

	// 1. Valid tar.gz verified via digest.
	relTar := ReleaseInfo{
		Tag:            "v1.11.4",
		Asset:          ReleaseAsset{Name: "sing-box-1.11.4-linux-amd64.tar.gz", DownloadURL: srv.URL + "/ok.tar.gz", Size: int64(len(tgzData))},
		ExpectedSHA256: tgzSHA,
	}
	var gotStages int
	binPath, ver, sha, err := rc.DownloadAndInstall(context.Background(), relTar, paths, "", "", func(_ DownloadProgress) {
		gotStages++
	})
	if err != nil {
		t.Fatalf("DownloadAndInstall(tar.gz): %v", err)
	}
	if binPath != paths.CoreBinaryPath("v1.11.4") || !strings.Contains(ver, "1.11.4") || sha != tgzSHA || gotStages == 0 {
		t.Fatalf("unexpected install result: path=%q ver=%q sha=%q stages=%d", binPath, ver, sha, gotStages)
	}

	// 2. Valid zip verified via digest.
	relZip := ReleaseInfo{
		Tag:            "v1.11.4-zip",
		Asset:          ReleaseAsset{Name: "sing-box-1.11.4-windows-amd64.zip", DownloadURL: srv.URL + "/ok.zip", Size: int64(len(zipData))},
		ExpectedSHA256: zipSHA,
	}
	zipBinPath, zipVer, _, err := rc.DownloadAndInstall(context.Background(), relZip, paths, "", "", nil)
	if err != nil || zipBinPath != paths.CoreBinaryPath("v1.11.4-zip") || !strings.Contains(zipVer, "1.11.4") {
		t.Fatalf("DownloadAndInstall(zip) = (%q, %q, %v)", zipBinPath, zipVer, err)
	}

	// 3. Fallback checksum file verification passes.
	relCS := ReleaseInfo{
		Tag:         "v1.11.4-cs",
		Asset:       ReleaseAsset{Name: "sing-box-1.11.4-linux-amd64.tar.gz", DownloadURL: srv.URL + "/ok.tar.gz"},
		ChecksumURL: srv.URL + "/checksums.txt",
	}
	if _, _, _, err := rc.DownloadAndInstall(context.Background(), relCS, paths, "", "", nil); err != nil {
		t.Fatalf("DownloadAndInstall(checksums.txt): %v", err)
	}

	// 4. Mismatched SHA256 fails and leaves no installed binary.
	relBad := ReleaseInfo{
		Tag:            "v1.11.4-bad",
		Asset:          ReleaseAsset{Name: "sing-box-1.11.4-linux-amd64.tar.gz", DownloadURL: srv.URL + "/ok.tar.gz"},
		ExpectedSHA256: strings.Repeat("0", 64),
	}
	if _, _, _, err := rc.DownloadAndInstall(context.Background(), relBad, paths, "", "", nil); err == nil {
		t.Fatal("expected SHA256 mismatch error")
	}
	if _, err := os.Stat(paths.CoreBinaryPath("v1.11.4-bad")); !os.IsNotExist(err) {
		t.Fatalf("expected no binary installed on SHA256 mismatch, err=%v", err)
	}

	// 5. Cancellation aborts cleanly without leaving partial files.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	relCancel := ReleaseInfo{
		Tag:   "v1.11.4-cancel",
		Asset: ReleaseAsset{Name: "sing-box-1.11.4-linux-amd64.tar.gz", DownloadURL: srv.URL + "/slow.tar.gz"},
	}
	if _, _, _, err := rc.DownloadAndInstall(ctx, relCancel, paths, "", "", nil); err == nil {
		t.Fatal("expected error on context cancellation")
	}
	if _, err := os.Stat(paths.CoreBinaryPath("v1.11.4-cancel")); !os.IsNotExist(err) {
		t.Fatalf("expected no partial binary after cancel, err=%v", err)
	}
}
