package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	StateVersion = 1

	ProxyModeInherit = "inherit"
	ProxyModeDirect  = "direct"
	ProxyModeCustom  = "custom"

	PreprocessModeInherit  = "inherit"
	PreprocessModeDisabled = "disabled"
	PreprocessModeCustom   = "custom"

	SubStatusNever = "never"
	SubStatusOK    = "ok"
	SubStatusError = "error"

	CoreSourceDownload = "download"
	CoreSourceImport   = "import"

	CoreProxyInherit = "inherit"
	CoreProxyDirect  = "direct"
	CoreProxyActive  = "active"

	DefaultUserAgent        = "sing-box"
	DefaultIntervalHours    = 24
	DefaultSysProxyHost     = "127.0.0.1"
	DefaultSysProxyPort     = 7890
	DefaultMixedListenPort  = 7890
	DefaultDelayTestURL     = "https://www.gstatic.com/generate_204"
	DefaultDelayTestTimeout = 5000
	MinDelayTestTimeoutMs   = 500
	MaxDelayTestTimeoutMs   = 30000
	MaxIntervalHours        = 24 * 30
)

// Settings stores global user configuration.
type Settings struct {
	SingBoxPath           string `json:"sing_box_path"`
	DefaultUserAgent      string `json:"default_user_agent"`
	GlobalProxyURL        string `json:"global_proxy_url"`
	SysProxyManual        bool   `json:"sys_proxy_manual"`
	SysProxyHost          string `json:"sys_proxy_host"`
	SysProxyPort          int    `json:"sys_proxy_port"`
	ReduceMotion          bool   `json:"reduce_motion"`
	DisableGPU            bool   `json:"disable_gpu"`
	CoreProxyMode         string `json:"core_proxy_mode"`
	GitHubMirrorURL       string `json:"github_mirror_url"`
	CoreIncludePreRelease bool   `json:"core_include_prerelease"`
	DelayTestURL          string `json:"delay_test_url"`
	DelayTestTimeoutMs    int    `json:"delay_test_timeout_ms"`
	PreprocessCmd         string `json:"preprocess_cmd"`
	OverrideMixedPort     bool   `json:"override_mixed_port"`
	MixedListenPort       int    `json:"mixed_listen_port"`
	MixedAllowLAN         bool   `json:"mixed_allow_lan"`
}

// ManagedCore describes a downloaded or locally imported sing-box kernel entry.
type ManagedCore struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Tag         string    `json:"tag,omitempty"`
	Source      string    `json:"source"`         // "download" | "import"
	Path        string    `json:"path,omitempty"` // absolute path for import; optional fallback
	PreRelease  bool      `json:"pre_release,omitempty"`
	SHA256      string    `json:"sha256,omitempty"`
	InstalledAt time.Time `json:"installed_at"`
}

// SubUserInfo holds parsed Subscription-Userinfo metadata.
type SubUserInfo struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
	Present  bool  `json:"present"`
}

// Subscription describes a sing-box JSON subscription entry and its sync status.
type Subscription struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	URL            string      `json:"url"`
	UserAgent      string      `json:"user_agent"`
	AutoUpdate     bool        `json:"auto_update"`
	IntervalHours  int         `json:"interval_hours"`
	ProxyMode      string      `json:"proxy_mode"`
	ProxyURL       string      `json:"proxy_url"`
	PreprocessMode string      `json:"preprocess_mode"`
	PreprocessCmd  string      `json:"preprocess_cmd"`
	LastUpdated    time.Time   `json:"last_updated"`
	LastChecked    time.Time   `json:"last_checked"`
	LastHash       string      `json:"last_hash"`
	LastStatus     string      `json:"last_status"`
	LastError      string      `json:"last_error"`
	UserInfo       SubUserInfo `json:"user_info"`
	HasConfig      bool        `json:"has_config"`
}

// AppState is the persisted state written to state.json.
type AppState struct {
	Version             int            `json:"version"`
	ActiveSubID         string         `json:"active_sub_id"`
	ActiveCoreID        string         `json:"active_core_id"`
	LastCoreRunning     bool           `json:"last_core_running"`
	LastSysProxyEnabled bool           `json:"last_sys_proxy_enabled"`
	Settings            Settings       `json:"settings"`
	Subscriptions       []Subscription `json:"subscriptions"`
	ManagedCores        []ManagedCore  `json:"managed_cores"`
}

// DefaultSettings returns sane default settings for a fresh portable install.
func DefaultSettings() Settings {
	return Settings{
		DefaultUserAgent:   DefaultUserAgent,
		SysProxyHost:       DefaultSysProxyHost,
		SysProxyPort:       DefaultSysProxyPort,
		CoreProxyMode:      CoreProxyInherit,
		DelayTestURL:       DefaultDelayTestURL,
		DelayTestTimeoutMs: DefaultDelayTestTimeout,
		MixedListenPort:    DefaultMixedListenPort,
	}
}

// Store manages thread-safe access and atomic persistence for AppState.
type Store struct {
	mu    sync.RWMutex
	paths *Paths
	state AppState
}

// OpenStore ensures portable directories exist and loads or initializes state.json.
func OpenStore(paths *Paths) (*Store, error) {
	if err := paths.EnsureDirs(); err != nil {
		return nil, err
	}
	s := &Store{
		paths: paths,
		state: AppState{
			Version:  StateVersion,
			Settings: DefaultSettings(),
		},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Paths returns the portable Paths associated with the store.
func (s *Store) Paths() *Paths { return s.paths }

func (s *Store) load() error {
	data, err := os.ReadFile(s.paths.StateFile())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s.saveLocked()
		}
		return fmt.Errorf("read state file: %w", err)
	}
	var loaded AppState
	if err := json.Unmarshal(data, &loaded); err != nil {
		return fmt.Errorf("parse state file: %w", err)
	}
	normalizeState(&loaded)
	s.state = loaded
	return nil
}

func normalizeState(st *AppState) {
	if st.Version == 0 {
		st.Version = StateVersion
	}
	if strings.TrimSpace(st.Settings.DefaultUserAgent) == "" {
		st.Settings.DefaultUserAgent = DefaultUserAgent
	}
	if strings.TrimSpace(st.Settings.SysProxyHost) == "" {
		st.Settings.SysProxyHost = DefaultSysProxyHost
	}
	if st.Settings.SysProxyPort <= 0 || st.Settings.SysProxyPort > 65535 {
		st.Settings.SysProxyPort = DefaultSysProxyPort
	}
	st.Settings.GitHubMirrorURL = strings.TrimSpace(st.Settings.GitHubMirrorURL)
	switch st.Settings.CoreProxyMode {
	case CoreProxyInherit, CoreProxyDirect, CoreProxyActive:
	default:
		st.Settings.CoreProxyMode = CoreProxyInherit
	}
	st.Settings.DelayTestURL = strings.TrimSpace(st.Settings.DelayTestURL)
	if st.Settings.DelayTestURL == "" {
		st.Settings.DelayTestURL = DefaultDelayTestURL
	}
	if st.Settings.DelayTestTimeoutMs < MinDelayTestTimeoutMs || st.Settings.DelayTestTimeoutMs > MaxDelayTestTimeoutMs {
		st.Settings.DelayTestTimeoutMs = DefaultDelayTestTimeout
	}
	st.Settings.PreprocessCmd = strings.TrimSpace(st.Settings.PreprocessCmd)
	if st.Settings.MixedListenPort <= 0 || st.Settings.MixedListenPort > 65535 {
		st.Settings.MixedListenPort = DefaultMixedListenPort
	}
	activeFound := false
	for i := range st.Subscriptions {
		sub := &st.Subscriptions[i]
		if sub.ID == "" {
			sub.ID = NewID()
		}
		if sub.IntervalHours <= 0 {
			sub.IntervalHours = DefaultIntervalHours
		}
		if sub.ProxyMode == "" {
			sub.ProxyMode = ProxyModeInherit
		}
		switch sub.PreprocessMode {
		case PreprocessModeInherit, PreprocessModeDisabled, PreprocessModeCustom:
		default:
			sub.PreprocessMode = PreprocessModeInherit
		}
		sub.PreprocessCmd = strings.TrimSpace(sub.PreprocessCmd)
		if sub.LastStatus == "" {
			sub.LastStatus = SubStatusNever
		}
		if sub.ID == st.ActiveSubID {
			activeFound = true
		}
	}
	if !activeFound {
		st.ActiveSubID = ""
	}
	coreActiveFound := false
	for i := range st.ManagedCores {
		mc := &st.ManagedCores[i]
		if mc.ID == "" {
			mc.ID = NewID()
		}
		mc.Name = strings.TrimSpace(mc.Name)
		mc.Version = strings.TrimSpace(mc.Version)
		mc.Tag = strings.TrimSpace(mc.Tag)
		mc.Path = strings.TrimSpace(mc.Path)
		mc.SHA256 = strings.TrimSpace(mc.SHA256)
		if mc.Source != CoreSourceDownload && mc.Source != CoreSourceImport {
			if mc.Tag != "" {
				mc.Source = CoreSourceDownload
			} else {
				mc.Source = CoreSourceImport
			}
		}
		if mc.ID == st.ActiveCoreID {
			coreActiveFound = true
		}
	}
	if !coreActiveFound {
		st.ActiveCoreID = ""
	}
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	data = append(data, '\n')
	return AtomicWriteFile(s.paths.StateFile(), data, 0o600)
}

// Snapshot returns a deep copy of the current AppState.
func (s *Store) Snapshot() AppState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.state
	cp.Subscriptions = make([]Subscription, len(s.state.Subscriptions))
	copy(cp.Subscriptions, s.state.Subscriptions)
	cp.ManagedCores = make([]ManagedCore, len(s.state.ManagedCores))
	copy(cp.ManagedCores, s.state.ManagedCores)
	return cp
}

// ResolveManagedCorePath returns the on-disk binary path for mc.
// Downloaded cores always resolve portably under data/cores/<tag>/.
func ResolveManagedCorePath(paths *Paths, mc ManagedCore) string {
	if mc.Source == CoreSourceDownload && strings.TrimSpace(mc.Tag) != "" {
		return paths.CoreBinaryPath(mc.Tag)
	}
	return strings.TrimSpace(mc.Path)
}

// ActiveCore returns the currently active managed core entry if set.
func (s *Store) ActiveCore() (ManagedCore, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.state.ActiveCoreID == "" {
		return ManagedCore{}, false
	}
	for _, mc := range s.state.ManagedCores {
		if mc.ID == s.state.ActiveCoreID {
			return mc, true
		}
	}
	return ManagedCore{}, false
}

// GetCore returns a copy of the managed core entry matching id.
func (s *Store) GetCore(id string) (ManagedCore, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, mc := range s.state.ManagedCores {
		if mc.ID == id {
			return mc, true
		}
	}
	return ManagedCore{}, false
}

// UpsertCore validates and saves a downloaded or imported core entry.
// When mc.ID is empty, downloaded cores deduplicate by Tag and imported cores by cleaned Path.
func (s *Store) UpsertCore(mc ManagedCore) (ManagedCore, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	mc.Name = strings.TrimSpace(mc.Name)
	mc.Version = strings.TrimSpace(mc.Version)
	mc.Tag = strings.TrimSpace(mc.Tag)
	mc.Path = strings.TrimSpace(mc.Path)
	mc.SHA256 = strings.TrimSpace(mc.SHA256)

	if mc.Name == "" {
		return ManagedCore{}, errors.New("内核名称不能为空")
	}
	switch mc.Source {
	case CoreSourceDownload:
		if mc.Tag == "" {
			return ManagedCore{}, errors.New("在线下载的内核缺少版本标签")
		}
		mc.Path = ""
	case CoreSourceImport:
		if mc.Path == "" {
			return ManagedCore{}, errors.New("导入的内核路径不能为空")
		}
		mc.Path = filepath.Clean(mc.Path)
	default:
		return ManagedCore{}, fmt.Errorf("未知内核来源: %q", mc.Source)
	}
	if mc.InstalledAt.IsZero() {
		mc.InstalledAt = time.Now()
	}

	if mc.ID != "" {
		updated := false
		for i := range s.state.ManagedCores {
			if s.state.ManagedCores[i].ID == mc.ID {
				s.state.ManagedCores[i] = mc
				updated = true
				break
			}
		}
		if !updated {
			return ManagedCore{}, fmt.Errorf("managed core %q not found", mc.ID)
		}
	} else {
		dupIdx := -1
		for i := range s.state.ManagedCores {
			existing := s.state.ManagedCores[i]
			if mc.Source == CoreSourceDownload && existing.Source == CoreSourceDownload && existing.Tag == mc.Tag {
				dupIdx = i
				break
			}
			if mc.Source == CoreSourceImport && existing.Source == CoreSourceImport && existing.Path == mc.Path {
				dupIdx = i
				break
			}
		}
		if dupIdx >= 0 {
			mc.ID = s.state.ManagedCores[dupIdx].ID
			s.state.ManagedCores[dupIdx] = mc
		} else {
			mc.ID = NewID()
			s.state.ManagedCores = append(s.state.ManagedCores, mc)
		}
	}

	if err := s.saveLocked(); err != nil {
		return ManagedCore{}, err
	}
	return mc, nil
}

// DeleteCore removes a managed core metadata entry and resets ActiveCoreID if it matched.
// Deleting files on disk is left to the caller so imported files are never touched.
func (s *Store) DeleteCore(id string) (ManagedCore, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.state.ManagedCores {
		if s.state.ManagedCores[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ManagedCore{}, fmt.Errorf("managed core %q not found", id)
	}

	deleted := s.state.ManagedCores[idx]
	s.state.ManagedCores = append(s.state.ManagedCores[:idx], s.state.ManagedCores[idx+1:]...)
	if s.state.ActiveCoreID == id {
		s.state.ActiveCoreID = ""
	}
	if err := s.saveLocked(); err != nil {
		return ManagedCore{}, err
	}
	return deleted, nil
}

// SetActiveCore selects the active managed core ID (empty string reverts to external/auto lookup).
func (s *Store) SetActiveCore(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" {
		found := false
		for _, mc := range s.state.ManagedCores {
			if mc.ID == id {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("managed core %q not found", id)
		}
	}
	s.state.ActiveCoreID = id
	return s.saveLocked()
}

// GetSubscription returns a copy of the subscription with the given ID.
func (s *Store) GetSubscription(id string) (Subscription, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sub := range s.state.Subscriptions {
		if sub.ID == id {
			return sub, true
		}
	}
	return Subscription{}, false
}

// ActiveSubscription returns the currently active subscription if set.
func (s *Store) ActiveSubscription() (Subscription, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.state.ActiveSubID == "" {
		return Subscription{}, false
	}
	for _, sub := range s.state.Subscriptions {
		if sub.ID == s.state.ActiveSubID {
			return sub, true
		}
	}
	return Subscription{}, false
}

// UpsertSubscription validates and saves a new or edited subscription.
func (s *Store) UpsertSubscription(sub Subscription) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sub.Name = strings.TrimSpace(sub.Name)
	sub.URL = strings.TrimSpace(sub.URL)
	sub.UserAgent = strings.TrimSpace(sub.UserAgent)
	sub.ProxyURL = strings.TrimSpace(sub.ProxyURL)
	if sub.ProxyMode == "" {
		sub.ProxyMode = ProxyModeInherit
	}
	sub.PreprocessCmd = strings.TrimSpace(sub.PreprocessCmd)
	if sub.PreprocessMode == "" {
		sub.PreprocessMode = PreprocessModeInherit
	}
	if sub.IntervalHours == 0 && !sub.AutoUpdate {
		sub.IntervalHours = DefaultIntervalHours
	}

	if err := ValidateSubscriptionInput(sub); err != nil {
		return Subscription{}, err
	}

	if sub.ID == "" {
		sub.ID = NewID()
		if sub.LastStatus == "" {
			sub.LastStatus = SubStatusNever
		}
		s.state.Subscriptions = append(s.state.Subscriptions, sub)
		if s.state.ActiveSubID == "" {
			s.state.ActiveSubID = sub.ID
		}
	} else {
		updated := false
		for i := range s.state.Subscriptions {
			if s.state.Subscriptions[i].ID == sub.ID {
				prev := s.state.Subscriptions[i]
				sub.LastUpdated = prev.LastUpdated
				sub.LastChecked = prev.LastChecked
				sub.LastHash = prev.LastHash
				sub.LastStatus = prev.LastStatus
				sub.LastError = prev.LastError
				sub.UserInfo = prev.UserInfo
				sub.HasConfig = prev.HasConfig
				s.state.Subscriptions[i] = sub
				updated = true
				break
			}
		}
		if !updated {
			return Subscription{}, fmt.Errorf("subscription %q not found", sub.ID)
		}
	}

	if err := s.saveLocked(); err != nil {
		return Subscription{}, err
	}
	return sub, nil
}

// DeleteSubscription removes a subscription and its cached profile files.
func (s *Store) DeleteSubscription(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.state.Subscriptions {
		if s.state.Subscriptions[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("subscription %q not found", id)
	}

	s.state.Subscriptions = append(s.state.Subscriptions[:idx], s.state.Subscriptions[idx+1:]...)
	if s.state.ActiveSubID == id {
		if len(s.state.Subscriptions) > 0 {
			s.state.ActiveSubID = s.state.Subscriptions[0].ID
		} else {
			s.state.ActiveSubID = ""
		}
	}

	if err := s.saveLocked(); err != nil {
		return err
	}
	for _, p := range []string{
		s.paths.ProfilePath(id),
		s.paths.RawProfilePath(id),
		s.paths.BackupPath(id),
		s.paths.TempPath(id),
		s.paths.RuntimeConfigPath(id),
	} {
		_ = os.Remove(p)
	}
	return nil
}

// SetActive sets the active subscription ID.
func (s *Store) SetActive(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" {
		found := false
		for _, sub := range s.state.Subscriptions {
			if sub.ID == id {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("subscription %q not found", id)
		}
	}
	s.state.ActiveSubID = id
	return s.saveLocked()
}

// SetLastCoreRunning persists whether the sing-box core was running before exit.
func (s *Store) SetLastCoreRunning(running bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.LastCoreRunning == running {
		return nil
	}
	s.state.LastCoreRunning = running
	return s.saveLocked()
}

// SetLastSysProxyEnabled persists whether OS system proxy was enabled before exit.
func (s *Store) SetLastSysProxyEnabled(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.LastSysProxyEnabled == enabled {
		return nil
	}
	s.state.LastSysProxyEnabled = enabled
	return s.saveLocked()
}

// UpdateSettings validates and persists global settings.
func (s *Store) UpdateSettings(st Settings) error {
	st.SingBoxPath = strings.TrimSpace(st.SingBoxPath)
	st.DefaultUserAgent = strings.TrimSpace(st.DefaultUserAgent)
	if st.DefaultUserAgent == "" {
		st.DefaultUserAgent = DefaultUserAgent
	}
	st.GlobalProxyURL = strings.TrimSpace(st.GlobalProxyURL)
	st.GitHubMirrorURL = strings.TrimSpace(st.GitHubMirrorURL)
	if strings.TrimSpace(st.CoreProxyMode) == "" {
		st.CoreProxyMode = CoreProxyInherit
	}
	st.SysProxyHost = strings.TrimSpace(st.SysProxyHost)
	if !st.SysProxyManual && st.SysProxyHost == "" {
		st.SysProxyHost = DefaultSysProxyHost
	}
	if !st.SysProxyManual && st.SysProxyPort == 0 {
		st.SysProxyPort = DefaultSysProxyPort
	}
	st.DelayTestURL = strings.TrimSpace(st.DelayTestURL)
	if st.DelayTestURL == "" {
		st.DelayTestURL = DefaultDelayTestURL
	}
	if st.DelayTestTimeoutMs == 0 {
		st.DelayTestTimeoutMs = DefaultDelayTestTimeout
	}
	st.PreprocessCmd = strings.TrimSpace(st.PreprocessCmd)
	if !st.OverrideMixedPort && st.MixedListenPort == 0 {
		st.MixedListenPort = DefaultMixedListenPort
	}
	if err := ValidateSettingsInput(st); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Settings = st
	return s.saveLocked()
}

// MutateSubscription applies fn to the subscription matching id and persists atomically.
func (s *Store) MutateSubscription(id string, fn func(*Subscription)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Subscriptions {
		if s.state.Subscriptions[i].ID == id {
			fn(&s.state.Subscriptions[i])
			return s.saveLocked()
		}
	}
	return fmt.Errorf("subscription %q not found", id)
}

// ValidateSubscriptionInput validates subscription form parameters.
func ValidateSubscriptionInput(sub Subscription) error {
	if strings.TrimSpace(sub.Name) == "" {
		return errors.New("订阅名称不能为空")
	}
	if err := validateHTTPURL(sub.URL); err != nil {
		return fmt.Errorf("订阅链接无效: %w", err)
	}
	if sub.AutoUpdate {
		if sub.IntervalHours < 1 || sub.IntervalHours > MaxIntervalHours {
			return fmt.Errorf("自动更新间隔需在 1 到 %d 小时之间", MaxIntervalHours)
		}
	}
	switch sub.ProxyMode {
	case ProxyModeInherit, ProxyModeDirect:
	case ProxyModeCustom:
		if strings.TrimSpace(sub.ProxyURL) == "" {
			return errors.New("选择自定义代理时必须填写代理地址")
		}
		if err := ValidateProxyURL(sub.ProxyURL); err != nil {
			return fmt.Errorf("自定义代理地址无效: %w", err)
		}
	default:
		return fmt.Errorf("未知拉取网络模式: %q", sub.ProxyMode)
	}
	switch sub.PreprocessMode {
	case "", PreprocessModeInherit, PreprocessModeDisabled:
	case PreprocessModeCustom:
		if strings.TrimSpace(sub.PreprocessCmd) == "" {
			return errors.New("选择自定义预处理时必须填写命令")
		}
	default:
		return fmt.Errorf("未知预处理模式: %q", sub.PreprocessMode)
	}
	return nil
}

// ResolvePreprocessCmd returns the effective preprocessing shell command for sub.
func ResolvePreprocessCmd(sub Subscription, st Settings) string {
	switch sub.PreprocessMode {
	case PreprocessModeDisabled:
		return ""
	case PreprocessModeCustom:
		return strings.TrimSpace(sub.PreprocessCmd)
	default:
		return strings.TrimSpace(st.PreprocessCmd)
	}
}

// ValidateSettingsInput validates global settings parameters.
func ValidateSettingsInput(st Settings) error {
	if strings.TrimSpace(st.GlobalProxyURL) != "" {
		if err := ValidateProxyURL(st.GlobalProxyURL); err != nil {
			return fmt.Errorf("全局订阅拉取代理无效: %w", err)
		}
	}
	if strings.TrimSpace(st.GitHubMirrorURL) != "" {
		if err := validateHTTPURL(st.GitHubMirrorURL); err != nil {
			return fmt.Errorf("GitHub 加速镜像地址无效: %w", err)
		}
	}
	switch st.CoreProxyMode {
	case "", CoreProxyInherit, CoreProxyDirect, CoreProxyActive:
	default:
		return fmt.Errorf("未知内核下载代理模式: %q", st.CoreProxyMode)
	}
	if st.SysProxyManual {
		if strings.TrimSpace(st.SysProxyHost) == "" {
			return errors.New("手动系统代理主机不能为空")
		}
		if st.SysProxyPort < 1 || st.SysProxyPort > 65535 {
			return errors.New("手动系统代理端口必须在 1 到 65535 之间")
		}
	}
	if strings.TrimSpace(st.DelayTestURL) != "" {
		if err := validateHTTPURL(st.DelayTestURL); err != nil {
			return fmt.Errorf("测速 URL 无效: %w", err)
		}
	}
	if st.DelayTestTimeoutMs != 0 && (st.DelayTestTimeoutMs < MinDelayTestTimeoutMs || st.DelayTestTimeoutMs > MaxDelayTestTimeoutMs) {
		return fmt.Errorf("测速超时必须在 %d 到 %d 毫秒之间", MinDelayTestTimeoutMs, MaxDelayTestTimeoutMs)
	}
	if st.OverrideMixedPort && (st.MixedListenPort < 1 || st.MixedListenPort > 65535) {
		return errors.New("监听端口覆写端口必须在 1 到 65535 之间")
	}
	return nil
}

func validateHTTPURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("仅支持 http 或 https 协议")
	}
	if u.Host == "" {
		return errors.New("缺少主机名")
	}
	return nil
}

// ValidateProxyURL validates an HTTP/HTTPS/SOCKS5 proxy URL.
func ValidateProxyURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("仅支持 http / https / socks5 / socks5h")
	}
	if u.Host == "" {
		return errors.New("缺少主机和端口")
	}
	return nil
}

// AtomicWriteFile writes data to a temporary file in the same directory and
// renames it into place atomically.
func AtomicWriteFile(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if err := AtomicReplaceFile(tmpPath, dst); err != nil {
		return err
	}
	tmpPath = ""
	return nil
}

// AtomicReplaceFile moves src onto dst, replacing any existing dst safely across platforms.
func AtomicReplaceFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if runtime.GOOS == "windows" {
		_ = os.Remove(dst)
		return os.Rename(src, dst)
	} else {
		return err
	}
}

// NewID generates a compact random hex identifier.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("sub-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
