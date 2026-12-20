package sub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"

	"boxarchive/internal/config"
	"boxarchive/internal/core"
)

const (
	maxSubscriptionBytes = 20 << 20 // 20 MiB
	httpFetchTimeout     = 30 * time.Second
)

// UpdateResult summarizes the outcome of updating one subscription.
type UpdateResult struct {
	SubID      string
	SubName    string
	Changed    bool
	Reloaded   bool
	RolledBack bool
	UserInfo   config.SubUserInfo
	Err        error
}

// ReloadHooks links Updater to the running sing-box core lifecycle.
type ReloadHooks struct {
	IsActiveRunning func() bool
	ReloadActive    func(profilePath, backupPath string) error
	OnUpdated       func(UpdateResult)
}

// Updater downloads, validates, atomically stores, and optionally reloads subscriptions.
type Updater struct {
	store    *config.Store
	hooks    ReloadHooks
	locksMu  sync.Mutex
	subLocks map[string]*sync.Mutex
}

// NewUpdater constructs a subscription Updater.
func NewUpdater(store *config.Store, hooks ReloadHooks) *Updater {
	return &Updater{
		store:    store,
		hooks:    hooks,
		subLocks: make(map[string]*sync.Mutex),
	}
}

func (u *Updater) lockFor(subID string) *sync.Mutex {
	u.locksMu.Lock()
	defer u.locksMu.Unlock()
	m, ok := u.subLocks[subID]
	if !ok {
		m = &sync.Mutex{}
		u.subLocks[subID] = m
	}
	return m
}

// Update fetches, validates via `sing-box check`, stores atomically on change,
// and reloads the active core (with automatic rollback on failure).
func (u *Updater) Update(ctx context.Context, subID string) UpdateResult {
	lock := u.lockFor(subID)
	lock.Lock()
	defer lock.Unlock()

	res := u.updateOnce(ctx, subID)
	if u.hooks.OnUpdated != nil {
		u.hooks.OnUpdated(res)
	}
	return res
}

func (u *Updater) updateOnce(ctx context.Context, subID string) UpdateResult {
	snap := u.store.Snapshot()
	var sub config.Subscription
	found := false
	for _, s := range snap.Subscriptions {
		if s.ID == subID {
			sub = s
			found = true
			break
		}
	}
	if !found {
		return UpdateResult{SubID: subID, Err: fmt.Errorf("订阅 %q 不存在", subID)}
	}

	res := UpdateResult{SubID: sub.ID, SubName: sub.Name}

	ua := strings.TrimSpace(sub.UserAgent)
	if ua == "" {
		ua = strings.TrimSpace(snap.Settings.DefaultUserAgent)
	}
	if ua == "" {
		ua = config.DefaultUserAgent
	}

	client, err := buildHTTPClient(sub, snap.Settings)
	if err != nil {
		res.Err = err
		u.recordError(sub.ID, err)
		return res
	}

	reqCtx, cancel := context.WithTimeout(ctx, httpFetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, sub.URL, nil)
	if err != nil {
		res.Err = fmt.Errorf("构造订阅请求失败: %w", err)
		u.recordError(sub.ID, res.Err)
		return res
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := client.Do(req)
	if err != nil {
		res.Err = fmt.Errorf("拉取订阅失败: %w", err)
		u.recordError(sub.ID, res.Err)
		return res
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := fmt.Sprintf("订阅服务器返回 HTTP %d", resp.StatusCode)
		if text := strings.TrimSpace(string(snippet)); text != "" {
			msg += ": " + text
		}
		res.Err = errors.New(msg)
		u.recordError(sub.ID, res.Err)
		return res
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBytes+1))
	if err != nil {
		res.Err = fmt.Errorf("读取订阅响应失败: %w", err)
		u.recordError(sub.ID, res.Err)
		return res
	}
	if len(body) > maxSubscriptionBytes {
		res.Err = errors.New("订阅响应超过 20 MiB 大小限制")
		u.recordError(sub.ID, res.Err)
		return res
	}

	userInfo := ParseUserInfo(resp.Header.Get("Subscription-Userinfo"))
	return u.applyAndCommit(ctx, sub, snap, body, userInfo, true)
}

// ReprocessSaved re-runs the effective preprocess command on the cached raw
// subscription payload (falling back to profile.json for legacy profiles) and
// validates/commits/reloads without fetching from the network.
func (u *Updater) ReprocessSaved(ctx context.Context, subID string) UpdateResult {
	lock := u.lockFor(subID)
	lock.Lock()
	defer lock.Unlock()

	res := u.reprocessOnce(ctx, subID)
	if u.hooks.OnUpdated != nil {
		u.hooks.OnUpdated(res)
	}
	return res
}

func (u *Updater) reprocessOnce(ctx context.Context, subID string) UpdateResult {
	snap := u.store.Snapshot()
	var sub config.Subscription
	found := false
	for _, s := range snap.Subscriptions {
		if s.ID == subID {
			sub = s
			found = true
			break
		}
	}
	if !found {
		return UpdateResult{SubID: subID, Err: fmt.Errorf("订阅 %q 不存在", subID)}
	}
	paths := u.store.Paths()
	rawBody, err := os.ReadFile(paths.RawProfilePath(sub.ID))
	if err != nil {
		rawBody, err = os.ReadFile(paths.ProfilePath(sub.ID))
		if err != nil {
			res := UpdateResult{SubID: sub.ID, SubName: sub.Name, Err: errors.New("本地尚无已缓存的订阅内容，请先更新订阅")}
			return res
		}
	}
	return u.applyAndCommit(ctx, sub, snap, rawBody, config.SubUserInfo{}, false)
}

func (u *Updater) applyAndCommit(ctx context.Context, sub config.Subscription, snap config.AppState, rawBody []byte, userInfo config.SubUserInfo, fromNetwork bool) UpdateResult {
	res := UpdateResult{SubID: sub.ID, SubName: sub.Name, UserInfo: userInfo}
	paths := u.store.Paths()

	binPath, err := core.ResolveActiveBinary(snap, paths)
	if err != nil {
		res.Err = err
		u.recordError(sub.ID, err)
		return res
	}

	profilePath := paths.ProfilePath(sub.ID)
	processed := rawBody
	if cmdLine := config.ResolvePreprocessCmd(sub, snap.Settings); cmdLine != "" {
		ppRes, ppErr := core.RunPreprocess(ctx, cmdLine, rawBody, core.PreprocessContext{
			WorkDir:     paths.DataDir(),
			SubID:       sub.ID,
			SubName:     sub.Name,
			ProfilePath: profilePath,
		})
		if ppErr != nil {
			res.Err = ppErr
			u.recordError(sub.ID, ppErr)
			return res
		}
		processed = ppRes.Output
	}

	tmpPath := paths.TempPath(sub.ID)
	if err := config.AtomicWriteFile(tmpPath, processed, 0o600); err != nil {
		res.Err = fmt.Errorf("写入临时配置失败: %w", err)
		u.recordError(sub.ID, res.Err)
		return res
	}
	defer func() { _ = os.Remove(tmpPath) }()

	// Strictly validate before touching existing profile or reloading.
	if err := core.ValidateConfig(ctx, binPath, tmpPath); err != nil {
		res.Err = err
		u.recordError(sub.ID, err)
		return res
	}

	rawPath := paths.RawProfilePath(sub.ID)
	if fromNetwork {
		if err := config.AtomicWriteFile(rawPath, rawBody, 0o600); err != nil {
			res.Err = fmt.Errorf("保存原始订阅缓存失败: %w", err)
			u.recordError(sub.ID, res.Err)
			return res
		}
	} else if _, err := os.Stat(rawPath); err != nil {
		_ = config.AtomicWriteFile(rawPath, rawBody, 0o600)
	}

	sum := sha256.Sum256(processed)
	newHash := hex.EncodeToString(sum[:])

	backupPath := paths.BackupPath(sub.ID)
	now := time.Now()

	existingBytes, readErr := os.ReadFile(profilePath)
	if readErr == nil && sub.HasConfig && sub.LastHash == newHash {
		_ = u.store.MutateSubscription(sub.ID, func(s *config.Subscription) {
			s.LastChecked = now
			if fromNetwork {
				s.LastUpdated = now
			}
			s.LastStatus = config.SubStatusOK
			s.LastError = ""
			if userInfo.Present {
				s.UserInfo = userInfo
			}
		})
		res.Changed = false
		return res
	}

	var prevHash string
	if readErr == nil && len(existingBytes) > 0 {
		prevSum := sha256.Sum256(existingBytes)
		prevHash = hex.EncodeToString(prevSum[:])
		if err := config.AtomicWriteFile(backupPath, existingBytes, 0o600); err != nil {
			res.Err = fmt.Errorf("备份旧配置失败: %w", err)
			u.recordError(sub.ID, res.Err)
			return res
		}
	}

	if err := config.AtomicReplaceFile(tmpPath, profilePath); err != nil {
		res.Err = fmt.Errorf("保存新配置失败: %w", err)
		u.recordError(sub.ID, res.Err)
		return res
	}
	res.Changed = true

	_ = u.store.MutateSubscription(sub.ID, func(s *config.Subscription) {
		s.HasConfig = true
		s.LastHash = newHash
		s.LastChecked = now
		if fromNetwork || s.LastUpdated.IsZero() {
			s.LastUpdated = now
		}
		s.LastStatus = config.SubStatusOK
		s.LastError = ""
		if userInfo.Present {
			s.UserInfo = userInfo
		}
	})

	isActive := u.store.Snapshot().ActiveSubID == sub.ID
	if isActive && u.hooks.IsActiveRunning != nil && u.hooks.IsActiveRunning() && u.hooks.ReloadActive != nil {
		if err := u.hooks.ReloadActive(profilePath, backupPath); err != nil {
			var rbErr *core.RollbackError
			if errors.As(err, &rbErr) && rbErr.RollbackErr == nil {
				res.RolledBack = true
				_ = u.store.MutateSubscription(sub.ID, func(s *config.Subscription) {
					s.LastHash = prevHash
					s.LastStatus = config.SubStatusError
					s.LastError = rbErr.Error()
				})
			} else {
				_ = u.store.MutateSubscription(sub.ID, func(s *config.Subscription) {
					s.LastStatus = config.SubStatusError
					s.LastError = err.Error()
				})
			}
			res.Err = err
			return res
		}
		res.Reloaded = true
	}

	return res
}

// ValidateSaved validates an already downloaded profile on disk using `sing-box check`.
func (u *Updater) ValidateSaved(ctx context.Context, subID string) error {
	lock := u.lockFor(subID)
	lock.Lock()
	defer lock.Unlock()

	snap := u.store.Snapshot()
	paths := u.store.Paths()
	profilePath := paths.ProfilePath(subID)
	if _, err := os.Stat(profilePath); err != nil {
		return fmt.Errorf("本地尚无已缓存的订阅配置，请先更新订阅")
	}
	binPath, err := core.ResolveActiveBinary(snap, paths)
	if err != nil {
		return err
	}

	err = core.ValidateConfig(ctx, binPath, profilePath)
	now := time.Now()
	if err != nil {
		_ = u.store.MutateSubscription(subID, func(s *config.Subscription) {
			s.LastChecked = now
			s.LastStatus = config.SubStatusError
			s.LastError = err.Error()
		})
		return err
	}
	_ = u.store.MutateSubscription(subID, func(s *config.Subscription) {
		s.LastChecked = now
		s.LastStatus = config.SubStatusOK
		s.LastError = ""
		s.HasConfig = true
	})
	return nil
}

func (u *Updater) recordError(subID string, err error) {
	now := time.Now()
	_ = u.store.MutateSubscription(subID, func(s *config.Subscription) {
		s.LastChecked = now
		s.LastStatus = config.SubStatusError
		s.LastError = err.Error()
	})
}

func buildHTTPClient(sub config.Subscription, st config.Settings) (*http.Client, error) {
	var rawProxy string
	switch sub.ProxyMode {
	case config.ProxyModeDirect:
		rawProxy = ""
	case config.ProxyModeCustom:
		rawProxy = strings.TrimSpace(sub.ProxyURL)
	default: // inherit
		rawProxy = strings.TrimSpace(st.GlobalProxyURL)
	}

	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}

	if rawProxy == "" {
		tr.Proxy = nil
		return &http.Client{Transport: tr, Timeout: httpFetchTimeout}, nil
	}

	if err := config.ValidateProxyURL(rawProxy); err != nil {
		return nil, fmt.Errorf("订阅拉取代理配置无效: %w", err)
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

	return &http.Client{Transport: tr, Timeout: httpFetchTimeout}, nil
}
