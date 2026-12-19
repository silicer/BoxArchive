package core

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/proxy"

	"boxarchive/internal/config"
)

const (
	DefaultReleasesAPIURL = "https://api.github.com/repos/SagerNet/sing-box/releases?per_page=30"
	maxArchiveBytes       = 256 << 20 // 256 MiB
	maxExtractedBinBytes  = 256 << 20 // 256 MiB
	maxChecksumBytes      = 1 << 20   // 1 MiB
	releaseUserAgent      = "BoxArchive/0.1.0"
)

// ReleaseAsset describes a single GitHub Release downloadable asset.
type ReleaseAsset struct {
	Name        string
	DownloadURL string
	Digest      string
	Size        int64
}

// ReleaseInfo summarizes a platform-compatible SagerNet/sing-box release.
type ReleaseInfo struct {
	Tag            string
	Name           string
	PreRelease     bool
	PublishedAt    time.Time
	Asset          ReleaseAsset
	ChecksumURL    string
	ExpectedSHA256 string
}

// DownloadProgress reports progress updates while downloading and installing a core.
type DownloadProgress struct {
	Tag        string
	Downloaded int64
	Total      int64
	Stage      string // "downloading" | "verifying" | "extracting" | "checking"
}

// ReleaseClient queries GitHub Releases and installs verified sing-box binaries.
type ReleaseClient struct {
	ReleasesAPIURL string
	GOOS           string
	GOARCH         string
}

// NewReleaseClient creates a ReleaseClient targeting SagerNet/sing-box on the current platform.
func NewReleaseClient() *ReleaseClient {
	return &ReleaseClient{
		ReleasesAPIURL: DefaultReleasesAPIURL,
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
	}
}

func (rc *ReleaseClient) apiURL() string {
	if strings.TrimSpace(rc.ReleasesAPIURL) != "" {
		return strings.TrimSpace(rc.ReleasesAPIURL)
	}
	return DefaultReleasesAPIURL
}

func (rc *ReleaseClient) goos() string {
	if rc.GOOS != "" {
		return rc.GOOS
	}
	return runtime.GOOS
}

func (rc *ReleaseClient) goarch() string {
	if rc.GOARCH != "" {
		return rc.GOARCH
	}
	return runtime.GOARCH
}

// BuildProxyHTTPClient constructs an *http.Client supporting direct connections
// as well as http/https/socks5/socks5h proxies.
func BuildProxyHTTPClient(proxyURL string, timeout time.Duration) (*http.Client, error) {
	rawProxy := strings.TrimSpace(proxyURL)
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
	}

	if rawProxy == "" {
		tr.Proxy = nil
		return &http.Client{Transport: tr, Timeout: timeout}, nil
	}

	if err := config.ValidateProxyURL(rawProxy); err != nil {
		return nil, fmt.Errorf("内核下载代理配置无效: %w", err)
	}
	u, err := url.Parse(rawProxy)
	if err != nil {
		return nil, err
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		tr.Proxy = http.ProxyURL(u)
	case "socks5", "socks5h":
		dialer, err := proxy.FromURL(u, proxy.Direct)
		if err != nil {
			return nil, fmt.Errorf("初始化 SOCKS5 代理失败: %w", err)
		}
		if ctxDialer, ok := dialer.(proxy.ContextDialer); ok {
			tr.DialContext = ctxDialer.DialContext
		} else {
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			}
		}
		tr.Proxy = nil
	default:
		return nil, fmt.Errorf("不支持的代理协议: %s", u.Scheme)
	}

	return &http.Client{Transport: tr, Timeout: timeout}, nil
}

// ApplyGitHubMirror prefixes targetURL with mirrorPrefix when non-empty.
func ApplyGitHubMirror(mirrorPrefix, targetURL string) string {
	prefix := strings.TrimSpace(mirrorPrefix)
	if prefix == "" {
		return targetURL
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return prefix + targetURL
}

// MatchPlatformAsset selects the standard sing-box archive for goos/goarch
// (excluding -legacy and -fips variants) plus an optional checksum asset URL.
func MatchPlatformAsset(tag string, assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, string, bool) {
	ver := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	if ver == "" {
		return ReleaseAsset{}, "", false
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	primary := fmt.Sprintf("sing-box-%s-%s-%s%s", ver, goos, goarch, ext)
	var muslFallback string
	if goos == "linux" {
		muslFallback = fmt.Sprintf("sing-box-%s-linux-%s-musl.tar.gz", ver, goarch)
	}

	var matched ReleaseAsset
	found := false
	for _, a := range assets {
		if a.Name == primary {
			matched = a
			found = true
			break
		}
	}
	if !found && muslFallback != "" {
		for _, a := range assets {
			if a.Name == muslFallback {
				matched = a
				found = true
				break
			}
		}
	}
	if !found {
		return ReleaseAsset{}, "", false
	}

	var checksumURL string
	lowerName := strings.ToLower(matched.Name)
	for _, a := range assets {
		ln := strings.ToLower(a.Name)
		if ln == lowerName+".sha256" || ln == lowerName+".sha256sum" {
			checksumURL = a.DownloadURL
			break
		}
		if checksumURL == "" && (ln == "checksums.txt" || ln == "sha256sums" || ln == "sha256sums.txt") {
			checksumURL = a.DownloadURL
		}
	}
	return matched, checksumURL, true
}

func parseSHA256Digest(digest string) string {
	d := strings.TrimSpace(digest)
	if len(d) >= 7 && strings.EqualFold(d[:7], "sha256:") {
		d = strings.TrimSpace(d[7:])
	}
	if len(d) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(d); err != nil {
		return ""
	}
	return strings.ToLower(d)
}

type githubReleaseDTO struct {
	TagName     string           `json:"tag_name"`
	Name        string           `json:"name"`
	Draft       bool             `json:"draft"`
	Prerelease  bool             `json:"prerelease"`
	PublishedAt time.Time        `json:"published_at"`
	Assets      []githubAssetDTO `json:"assets"`
}

type githubAssetDTO struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
	Size               int64  `json:"size"`
}

// FetchReleases retrieves compatible SagerNet/sing-box releases from GitHub.
// Direct API access (via proxyURL) is attempted first; if it fails and mirrorURL
// is set, it falls back once to mirrorURL-prefixed API URL.
func (rc *ReleaseClient) FetchReleases(ctx context.Context, includePreRelease bool, proxyURL, mirrorURL string) ([]ReleaseInfo, error) {
	client, err := BuildProxyHTTPClient(proxyURL, 25*time.Second)
	if err != nil {
		return nil, err
	}

	api := rc.apiURL()
	dtos, err := fetchReleaseList(ctx, client, api)
	if err != nil && strings.TrimSpace(mirrorURL) != "" {
		mirrorAPI := ApplyGitHubMirror(mirrorURL, api)
		var mirrorErr error
		dtos, mirrorErr = fetchReleaseList(ctx, client, mirrorAPI)
		if mirrorErr != nil {
			return nil, fmt.Errorf("查询 GitHub Releases 失败（直连: %v；镜像回退: %v）", err, mirrorErr)
		}
	} else if err != nil {
		return nil, fmt.Errorf("查询 GitHub Releases 失败: %w", err)
	}

	goos, goarch := rc.goos(), rc.goarch()
	out := make([]ReleaseInfo, 0, len(dtos))
	for _, d := range dtos {
		if d.Draft {
			continue
		}
		if d.Prerelease && !includePreRelease {
			continue
		}
		assets := make([]ReleaseAsset, 0, len(d.Assets))
		for _, a := range d.Assets {
			assets = append(assets, ReleaseAsset{
				Name:        a.Name,
				DownloadURL: a.BrowserDownloadURL,
				Digest:      a.Digest,
				Size:        a.Size,
			})
		}
		matched, checksumURL, ok := MatchPlatformAsset(d.TagName, assets, goos, goarch)
		if !ok {
			continue
		}
		name := strings.TrimSpace(d.Name)
		if name == "" {
			name = d.TagName
		}
		out = append(out, ReleaseInfo{
			Tag:            strings.TrimSpace(d.TagName),
			Name:           name,
			PreRelease:     d.Prerelease,
			PublishedAt:    d.PublishedAt,
			Asset:          matched,
			ChecksumURL:    checksumURL,
			ExpectedSHA256: parseSHA256Digest(matched.Digest),
		})
	}
	return out, nil
}

func fetchReleaseList(ctx context.Context, client *http.Client, targetURL string) ([]githubReleaseDTO, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", releaseUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if t := strings.TrimSpace(string(snippet)); t != "" {
			msg += ": " + t
		}
		return nil, errors.New(msg)
	}

	var dtos []githubReleaseDTO
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&dtos); err != nil {
		return nil, fmt.Errorf("解析版本列表 JSON 失败: %w", err)
	}
	return dtos, nil
}

// DownloadAndInstall downloads rel, verifies SHA256 when available, extracts the
// sing-box binary safely into data/cores/<tag>/, verifies it with `sing-box version`,
// and atomically commits it into place.
func (rc *ReleaseClient) DownloadAndInstall(
	ctx context.Context,
	rel ReleaseInfo,
	paths *config.Paths,
	proxyURL, mirrorURL string,
	onProgress func(DownloadProgress),
) (binPath, version, sha256Hex string, err error) {
	if strings.TrimSpace(rel.Tag) == "" || strings.TrimSpace(rel.Asset.DownloadURL) == "" {
		return "", "", "", errors.New("无效的内核版本信息")
	}
	emit := func(downloaded, total int64, stage string) {
		if onProgress != nil {
			onProgress(DownloadProgress{
				Tag:        rel.Tag,
				Downloaded: downloaded,
				Total:      total,
				Stage:      stage,
			})
		}
	}

	client, err := BuildProxyHTTPClient(proxyURL, 0)
	if err != nil {
		return "", "", "", err
	}
	if err := os.MkdirAll(paths.CoresDir(), 0o755); err != nil {
		return "", "", "", fmt.Errorf("创建内核目录失败: %w", err)
	}

	tmpArc, err := os.CreateTemp(paths.CoresDir(), ".dl-*")
	if err != nil {
		return "", "", "", fmt.Errorf("创建临时下载文件失败: %w", err)
	}
	tmpArcPath := tmpArc.Name()
	defer func() {
		_ = tmpArc.Close()
		_ = os.Remove(tmpArcPath)
	}()

	downloadURL := ApplyGitHubMirror(mirrorURL, rel.Asset.DownloadURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", "", "", fmt.Errorf("构造下载请求失败: %w", err)
	}
	req.Header.Set("User-Agent", releaseUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", fmt.Errorf("下载内核失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", "", fmt.Errorf("下载内核失败: HTTP %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = rel.Asset.Size
	}
	emit(0, total, "downloading")

	hasher := sha256.New()
	var downloaded int64
	buf := make([]byte, 32*1024)
	lastEmit := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxArchiveBytes {
				return "", "", "", errors.New("内核压缩包超过 256 MiB 安全限制")
			}
			chunk := buf[:n]
			if _, werr := tmpArc.Write(chunk); werr != nil {
				return "", "", "", fmt.Errorf("写入临时压缩包失败: %w", werr)
			}
			_, _ = hasher.Write(chunk)
			if time.Since(lastEmit) >= 100*time.Millisecond {
				emit(downloaded, total, "downloading")
				lastEmit = time.Now()
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return "", "", "", fmt.Errorf("下载内核中断: %w", rerr)
		}
	}
	if err := tmpArc.Close(); err != nil {
		return "", "", "", err
	}
	emit(downloaded, max(total, downloaded), "verifying")

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	expectedSHA := parseSHA256Digest(rel.ExpectedSHA256)
	if expectedSHA == "" && strings.TrimSpace(rel.ChecksumURL) != "" {
		csURL := ApplyGitHubMirror(mirrorURL, rel.ChecksumURL)
		expectedSHA, err = fetchExpectedSHA256(ctx, client, csURL, rel.Asset.Name)
		if err != nil {
			return "", "", "", fmt.Errorf("获取 SHA256 校验文件失败: %w", err)
		}
	}
	if expectedSHA != "" && !strings.EqualFold(actualSHA, expectedSHA) {
		return "", "", "", fmt.Errorf("SHA256 校验失败: 期望 %s，实际 %s", expectedSHA, actualSHA)
	}

	emit(downloaded, max(total, downloaded), "extracting")

	coreDir := paths.CoreDir(rel.Tag)
	coreDirExisted := false
	if _, statErr := os.Stat(coreDir); statErr == nil {
		coreDirExisted = true
	}
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		return "", "", "", fmt.Errorf("创建内核版本目录失败: %w", err)
	}

	binName := config.CoreBinaryName()
	tmpBin, err := os.CreateTemp(coreDir, ".bin-*")
	if err != nil {
		if !coreDirExisted {
			_ = os.RemoveAll(coreDir)
		}
		return "", "", "", fmt.Errorf("创建临时内核文件失败: %w", err)
	}
	tmpBinPath := tmpBin.Name()
	_ = tmpBin.Close()

	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpBinPath)
			if !coreDirExisted {
				_ = os.Remove(coreDir)
			}
		}
	}()

	if strings.HasSuffix(strings.ToLower(rel.Asset.Name), ".zip") {
		err = extractBinaryFromZip(tmpArcPath, binName, tmpBinPath)
	} else if strings.HasSuffix(strings.ToLower(rel.Asset.Name), ".tar.gz") || strings.HasSuffix(strings.ToLower(rel.Asset.Name), ".tgz") {
		err = extractBinaryFromTarGz(tmpArcPath, binName, tmpBinPath)
	} else {
		err = fmt.Errorf("不支持的压缩包格式: %s", rel.Asset.Name)
	}
	if err != nil {
		return "", "", "", err
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpBinPath, 0o755); err != nil {
			return "", "", "", fmt.Errorf("设置内核可执行权限失败: %w", err)
		}
	}

	emit(downloaded, max(total, downloaded), "checking")

	ver, err := CheckVersion(ctx, tmpBinPath)
	if err != nil {
		return "", "", "", fmt.Errorf("内核版本自检失败: %w", err)
	}

	finalPath := paths.CoreBinaryPath(rel.Tag)
	if err := config.AtomicReplaceFile(tmpBinPath, finalPath); err != nil {
		return "", "", "", fmt.Errorf("安装内核文件失败: %w", err)
	}
	committed = true
	return finalPath, ver, actualSHA, nil
}

func fetchExpectedSHA256(ctx context.Context, client *http.Client, targetURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", releaseUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(io.LimitReader(resp.Body, maxChecksumBytes))
	var firstOnlyHash string
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		h := parseSHA256Digest(fields[0])
		if h == "" {
			continue
		}
		if len(fields) == 1 {
			if firstOnlyHash == "" {
				firstOnlyHash = h
			}
			continue
		}
		fname := strings.TrimPrefix(fields[len(fields)-1], "*")
		if filepath.Base(fname) == assetName {
			return h, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if firstOnlyHash != "" {
		return firstOnlyHash, nil
	}
	return "", fmt.Errorf("校验文件中未找到 %s 的 SHA256", assetName)
}

func extractBinaryFromZip(archivePath, targetName, dstPath string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开 zip 压缩包失败: %w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if filepath.Base(strings.ReplaceAll(f.Name, `\`, "/")) != targetName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("读取 zip 内核文件失败: %w", err)
		}
		err = writeLimitedFile(dstPath, rc)
		_ = rc.Close()
		return err
	}
	return fmt.Errorf("压缩包中未找到 %s", targetName)
}

func extractBinaryFromTarGz(archivePath, targetName, dstPath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("打开 tar.gz 压缩包失败: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解压 gzip 失败: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 条目失败: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(strings.ReplaceAll(hdr.Name, `\`, "/")) != targetName {
			continue
		}
		return writeLimitedFile(dstPath, tr)
	}
	return fmt.Errorf("压缩包中未找到 %s", targetName)
}

func writeLimitedFile(dstPath string, src io.Reader) error {
	out, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o700)
	if err != nil {
		return fmt.Errorf("写入目标内核文件失败: %w", err)
	}
	n, err := io.Copy(out, io.LimitReader(src, maxExtractedBinBytes+1))
	if err != nil {
		_ = out.Close()
		return fmt.Errorf("解压内核文件失败: %w", err)
	}
	if n > maxExtractedBinBytes {
		_ = out.Close()
		return errors.New("解压后的内核文件超过 256 MiB 安全限制")
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
