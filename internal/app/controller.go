// Package app coordinates BoxArchive's store, sing-box core manager,
// subscription updater/scheduler, system proxy controller, autostart, window,
// and system tray lifecycle.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"boxarchive/internal/config"
	"boxarchive/internal/core"
	"boxarchive/internal/sub"
	"boxarchive/internal/sysproxy"
)

// Notice represents a transient status feedback message for the UI.
type Notice struct {
	ID      uint64
	Level   string // "info", "ok", "warn", "error"
	Message string
	Time    time.Time
}

// CoreDownloadState exposes live release download/install progress to the UI.
type CoreDownloadState struct {
	Active          bool
	Tag             string
	Downloaded      int64
	Total           int64
	Stage           string
	Err             string
	LastInstalledID string
}

// ProxyState exposes live or offline proxy groups and delay-test status to the UI.
type ProxyState struct {
	Mode         core.ControlMode
	Offline      bool
	Groups       []core.ProxyGroup
	TestingNodes map[string]bool
	TestingGroup string
	LastError    string
	UpdatedAt    time.Time
}

// UIState is a consistent, immutable snapshot consumed by the UI frame builder.
type UIState struct {
	AppState         config.AppState
	Core             core.Snapshot
	CoreDownload     CoreDownloadState
	Proxy            ProxyState
	ActiveCoreLabel  string
	ActiveCorePath   string
	LogSeq           uint64
	LogCount         int
	SysProxyEnabled  bool
	SysProxyEndpoint sysproxy.Endpoint
	SysProxyPreview  string
	OpenAtLogin      bool
	BusySubIDs       map[string]bool
	UpdatingAll      bool
	Notice           Notice
	DataDir          string
}

// Controller wires together all subsystems cleanly without blocking the UI thread.
type Controller struct {
	store         *config.Store
	coreMgr       *core.Manager
	updater       *sub.Updater
	scheduler     *sub.Scheduler
	sysProxy      *sysproxy.Controller
	releaseClient *core.ReleaseClient

	rootCtx context.Context
	cancel  context.CancelFunc

	mu                 sync.Mutex
	win                *mygo.Window
	winFactory         func() *mygo.Window
	trayMgr            *TrayManager
	busySubIDs         map[string]bool
	updatingAll        bool
	noticeSeq          uint64
	notice             Notice
	quitting           bool
	previewDirty       bool
	cachedProxyPreview string
	onChange           []func()
	onSettingsSaved    func(config.Settings)

	dlState  CoreDownloadState
	dlCancel context.CancelFunc

	proxyClient        *core.ProxyClient
	proxyCancel        context.CancelFunc
	proxyGen           uint64
	proxyState         ProxyState
	offlineGroupsDirty bool
	proxyBaselines     map[string]time.Time
	proxyBatchNodes    map[string]bool

	logsVisible      atomic.Bool
	logNotifyPending atomic.Bool

	openAtLoginFn    func() bool
	setOpenAtLoginFn func(bool) error
	openFileDialogFn func(title string, filters []mygo.FileFilter) (string, error)
}

// NewController constructs a Controller for store and coreMgr.
func NewController(store *config.Store, coreMgr *core.Manager, sp *sysproxy.Controller) *Controller {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Controller{
		store:              store,
		coreMgr:            coreMgr,
		sysProxy:           sp,
		releaseClient:      core.NewReleaseClient(),
		rootCtx:            ctx,
		cancel:             cancel,
		busySubIDs:         make(map[string]bool),
		previewDirty:       true,
		offlineGroupsDirty: true,
		proxyState: ProxyState{
			Offline:      true,
			TestingNodes: make(map[string]bool),
		},
		proxyBaselines:  make(map[string]time.Time),
		proxyBatchNodes: make(map[string]bool),
		openAtLoginFn: func() bool {
			return mygo.App.OpenAtLogin()
		},
		setOpenAtLoginFn: func(on bool) error {
			return mygo.App.SetOpenAtLogin(on)
		},
	}
	c.openFileDialogFn = func(title string, filters []mygo.FileFilter) (string, error) {
		c.mu.Lock()
		parent := c.win
		c.mu.Unlock()
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:  parent,
			Title:   title,
			Filters: filters,
		})
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], nil
	}

	c.updater = sub.NewUpdater(store, sub.ReloadHooks{
		IsActiveRunning: coreMgr.IsRunning,
		ReloadActive: func(profilePath, backupPath string) error {
			return c.reloadProfileLockedSafe(profilePath, backupPath)
		},
		OnUpdated: func(res sub.UpdateResult) {
			c.handleUpdateResult(res)
		},
	})
	c.scheduler = sub.NewScheduler(store, c.updater)

	coreMgr.SetCallbacks(
		func(_ core.Snapshot) {
			c.notifyChanged()
		},
		func(_ core.LogEntry) {
			c.scheduleLogInvalidate()
		},
		func(err error) {
			c.detachProxyControl()
			c.markOfflineGroupsDirty()
			// Ensure OS system proxy is disabled immediately if sing-box crashes or stops unexpectedly.
			if enabled, _ := c.sysProxy.Status(); enabled {
				if disErr := c.sysProxy.Disable(); disErr != nil {
					c.coreMgr.AppendAppLog("error", fmt.Sprintf("内核异常退出后恢复系统代理失败: %v", disErr))
				} else {
					c.coreMgr.AppendAppLog("warn", "内核异常退出，已自动关闭系统代理")
				}
			}
			c.setNotice("error", fmt.Sprintf("sing-box 意外退出: %v", err))
		},
	)

	return c
}

// SetAutostartHooks overrides the login-item getters/setters (primarily for tests).
func (c *Controller) SetAutostartHooks(get func() bool, set func(bool) error) {
	c.mu.Lock()
	c.openAtLoginFn = get
	c.setOpenAtLoginFn = set
	c.mu.Unlock()
}

// SetReleaseClient overrides the GitHub release client (primarily for tests).
func (c *Controller) SetReleaseClient(rc *core.ReleaseClient) {
	c.mu.Lock()
	if rc != nil {
		c.releaseClient = rc
	}
	c.mu.Unlock()
}

// SetOpenFileDialogHook overrides the native file picker dialog (primarily for tests).
func (c *Controller) SetOpenFileDialogHook(fn func(title string, filters []mygo.FileFilter) (string, error)) {
	c.mu.Lock()
	c.openFileDialogFn = fn
	c.mu.Unlock()
}

// AttachWindow binds the main application window for thread-safe invalidation.
func (c *Controller) AttachWindow(w *mygo.Window) {
	c.mu.Lock()
	c.win = w
	c.mu.Unlock()
}

// DetachWindow clears the active window reference when w has closed.
func (c *Controller) DetachWindow(w *mygo.Window) {
	c.mu.Lock()
	if c.win == w {
		c.win = nil
	}
	c.mu.Unlock()
	c.SetLogsVisible(false)
}

// SetWindowFactory configures lazy window construction when the window is reopened from tray.
func (c *Controller) SetWindowFactory(fn func() *mygo.Window) {
	c.mu.Lock()
	c.winFactory = fn
	c.mu.Unlock()
}

// SetSettingsSavedHook registers a callback invoked after settings are saved.
func (c *Controller) SetSettingsSavedHook(fn func(config.Settings)) {
	c.mu.Lock()
	c.onSettingsSaved = fn
	c.mu.Unlock()
}

// HasOpenWindow reports whether a main window instance is currently alive.
func (c *Controller) HasOpenWindow() bool {
	c.mu.Lock()
	open := c.win != nil
	c.mu.Unlock()
	return open
}

// SetLogsVisible marks whether the Logs tab is actively shown in an open window.
func (c *Controller) SetLogsVisible(visible bool) {
	c.logsVisible.Store(visible)
}

// LogsCopy returns a copy of buffered log entries for the Logs tab and clipboard export.
func (c *Controller) LogsCopy() []core.LogEntry {
	return c.coreMgr.Logs()
}

// AttachTray binds the system tray manager.
func (c *Controller) AttachTray(tm *TrayManager) {
	c.mu.Lock()
	c.trayMgr = tm
	c.mu.Unlock()
}

// OnChange registers a state-change observer (returns an unsubscribe function).
func (c *Controller) OnChange(fn func()) func() {
	c.mu.Lock()
	c.onChange = append(c.onChange, fn)
	idx := len(c.onChange) - 1
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		if idx < len(c.onChange) {
			c.onChange[idx] = nil
		}
		c.mu.Unlock()
	}
}

// Store returns the persistent Store.
func (c *Controller) Store() *config.Store { return c.store }

// Core returns the core Manager.
func (c *Controller) Core() *core.Manager { return c.coreMgr }

// IsQuitting reports whether application shutdown has started.
func (c *Controller) IsQuitting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quitting
}

// SetQuitting marks whether quit is in progress (and cleared if canceled).
func (c *Controller) SetQuitting(v bool) {
	c.mu.Lock()
	c.quitting = v
	c.mu.Unlock()
}

// Snapshot builds a consistent UIState snapshot for rendering and menu building
// without reading profile JSON from disk or copying log entries.
func (c *Controller) Snapshot() UIState {
	appState := c.store.Snapshot()
	coreSnap := c.coreMgr.Snapshot()
	logSeq, logCount := c.coreMgr.LogMeta()
	spEnabled, spEp := c.sysProxy.Status()

	c.mu.Lock()
	busy := make(map[string]bool, len(c.busySubIDs))
	for k, v := range c.busySubIDs {
		busy[k] = v
	}
	updatingAll := c.updatingAll
	notice := c.notice
	openLoginFn := c.openAtLoginFn
	preview := c.cachedProxyPreview
	dirty := c.previewDirty
	dlState := c.dlState
	offlineDirty := c.offlineGroupsDirty
	c.mu.Unlock()

	if dirty {
		resolved := ""
		if ep, err := c.ResolveProxyEndpoint(); err == nil {
			resolved = ep.Address()
		}
		c.mu.Lock()
		if c.previewDirty {
			c.cachedProxyPreview = resolved
			c.previewDirty = false
		}
		preview = c.cachedProxyPreview
		c.mu.Unlock()
	}

	if offlineDirty && !c.coreMgr.IsRunning() {
		var groups []core.ProxyGroup
		var loadErr string
		if appState.ActiveSubID != "" {
			profilePath := c.store.Paths().ProfilePath(appState.ActiveSubID)
			if _, err := os.Stat(profilePath); err == nil {
				parsed, perr := core.ParseOfflineProxyGroups(profilePath)
				if perr != nil {
					loadErr = perr.Error()
				} else {
					groups = parsed
				}
			}
		}
		c.mu.Lock()
		if c.offlineGroupsDirty && !c.coreMgr.IsRunning() {
			c.proxyState = ProxyState{
				Mode:         core.ControlModeNone,
				Offline:      true,
				Groups:       groups,
				TestingNodes: make(map[string]bool),
				LastError:    loadErr,
			}
			c.offlineGroupsDirty = false
		}
		c.mu.Unlock()
	}

	c.mu.Lock()
	proxySnap := cloneProxyState(c.proxyState)
	c.mu.Unlock()

	openAtLogin := false
	if openLoginFn != nil {
		openAtLogin = openLoginFn()
	}

	paths := c.store.Paths()
	activeCoreLabel, activeCorePath := describeActiveCore(appState, coreSnap, paths)

	return UIState{
		AppState:         appState,
		Core:             coreSnap,
		CoreDownload:     dlState,
		Proxy:            proxySnap,
		ActiveCoreLabel:  activeCoreLabel,
		ActiveCorePath:   activeCorePath,
		LogSeq:           logSeq,
		LogCount:         logCount,
		SysProxyEnabled:  spEnabled,
		SysProxyEndpoint: spEp,
		SysProxyPreview:  preview,
		OpenAtLogin:      openAtLogin,
		BusySubIDs:       busy,
		UpdatingAll:      updatingAll,
		Notice:           notice,
		DataDir:          paths.DataDir(),
	}
}

func describeActiveCore(st config.AppState, coreSnap core.Snapshot, paths *config.Paths) (label, path string) {
	if st.ActiveCoreID != "" {
		for _, mc := range st.ManagedCores {
			if mc.ID == st.ActiveCoreID {
				lbl := mc.Name
				if lbl == "" {
					lbl = mc.Tag
				}
				return lbl, config.ResolveManagedCorePath(paths, mc)
			}
		}
		return "未找到已选内核", ""
	}
	if strings.TrimSpace(st.Settings.SingBoxPath) != "" {
		return "外部指定路径", strings.TrimSpace(st.Settings.SingBoxPath)
	}
	return "自动查找 (程序目录 / PATH)", coreSnap.BinaryPath
}

// ResolveProxyEndpoint computes the active system proxy endpoint in priority order:
// 1. manual system proxy override
// 2. runtime mixed inbound port override (always connects via 127.0.0.1 even when Allow LAN is on)
// 3. parsing the active subscription's inbounds.
func (c *Controller) ResolveProxyEndpoint() (sysproxy.Endpoint, error) {
	snap := c.store.Snapshot()
	if snap.Settings.SysProxyManual {
		if err := config.ValidateSettingsInput(snap.Settings); err != nil {
			return sysproxy.Endpoint{}, err
		}
		return sysproxy.Endpoint{
			Host: snap.Settings.SysProxyHost,
			Port: snap.Settings.SysProxyPort,
			Type: "mixed",
		}, nil
	}
	if snap.Settings.OverrideMixedPort {
		if err := config.ValidateSettingsInput(snap.Settings); err != nil {
			return sysproxy.Endpoint{}, err
		}
		return sysproxy.Endpoint{
			Host: "127.0.0.1",
			Port: snap.Settings.MixedListenPort,
			Type: "mixed",
		}, nil
	}

	if snap.ActiveSubID == "" {
		return sysproxy.Endpoint{}, errors.New("未选择当前订阅")
	}
	profilePath := c.store.Paths().ProfilePath(snap.ActiveSubID)
	if _, err := os.Stat(profilePath); err != nil {
		return sysproxy.Endpoint{}, errors.New("当前订阅尚无本地配置，请先更新订阅")
	}
	return sysproxy.ParseInboundProxyFile(profilePath)
}

// HandleStartup starts background auto-update scheduling and restores the
// previous running state (sing-box core and system proxy) when LastCoreRunning
// was true before the app exited.
func (c *Controller) HandleStartup(openedAtLogin bool) {
	_ = openedAtLogin
	c.scheduler.Start(c.rootCtx)
	if !c.store.Snapshot().LastCoreRunning {
		return
	}
	go c.autoStartOnLaunch()
}

func (c *Controller) autoStartOnLaunch() {
	snap := c.store.Snapshot()
	if !snap.LastCoreRunning {
		return
	}
	paths := c.store.Paths()
	chosen, ok := pickAutoStartSubscription(snap, paths)
	if !ok {
		c.coreMgr.AppendAppLog("info", "未找到上次校验通过的可用订阅，跳过自动启动")
		return
	}
	if chosen.ID != snap.ActiveSubID {
		if err := c.store.SetActive(chosen.ID); err != nil {
			c.coreMgr.AppendAppLog("warn", fmt.Sprintf("自动切换至可用订阅「%s」失败: %v", chosen.Name, err))
			return
		}
		c.invalidateProxyPreview()
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("优先订阅不可用，已自动切换至「%s」并尝试启动", chosen.Name))
	}
	if err := c.StartCore(); err != nil {
		c.coreMgr.AppendAppLog("warn", fmt.Sprintf("自动启动 sing-box 失败: %v", err))
		return
	}
	if snap.LastSysProxyEnabled {
		ep, err := c.ResolveProxyEndpoint()
		if err != nil {
			c.coreMgr.AppendAppLog("warn", fmt.Sprintf("恢复系统代理失败（无法解析端口）: %v", err))
			return
		}
		if err := c.sysProxy.Enable(ep); err != nil {
			c.coreMgr.AppendAppLog("warn", fmt.Sprintf("恢复系统代理失败: %v", err))
			return
		}
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("已自动恢复系统代理: %s", ep.Address()))
		c.notifyChanged()
	}
}

func pickAutoStartSubscription(snap config.AppState, paths *config.Paths) (config.Subscription, bool) {
	isUsable := func(s config.Subscription) bool {
		if !s.HasConfig || s.LastStatus != config.SubStatusOK {
			return false
		}
		info, err := os.Stat(paths.ProfilePath(s.ID))
		return err == nil && !info.IsDir()
	}
	if snap.ActiveSubID != "" {
		for _, s := range snap.Subscriptions {
			if s.ID == snap.ActiveSubID && isUsable(s) {
				return s, true
			}
		}
	}
	for _, s := range snap.Subscriptions {
		if isUsable(s) {
			return s, true
		}
	}
	return config.Subscription{}, false
}

// Shutdown stops background schedulers, disables the OS system proxy, and stops
// sing-box without clearing LastCoreRunning/LastSysProxyEnabled so the next
// launch can restore the previous session.
func (c *Controller) Shutdown() {
	c.SetQuitting(true)
	c.scheduler.Stop()
	c.detachProxyControl()
	if enabled, _ := c.sysProxy.Status(); enabled {
		_ = c.sysProxy.Disable()
	}
	_ = c.coreMgr.Stop()
	c.cancel()
}

func (c *Controller) prepareRuntimeConfigFor(binPath, profilePath, subID string) (string, core.ControlEndpoint, error) {
	ver, _ := core.CheckVersion(c.rootCtx, binPath)
	st := c.store.Snapshot().Settings
	runtimePath := c.store.Paths().RuntimeConfigPath(subID)
	ep, err := core.PrepareRuntimeConfigWithOptions(profilePath, runtimePath, ver, core.RuntimeOptions{
		OverrideMixedPort: st.OverrideMixedPort,
		MixedListenPort:   st.MixedListenPort,
		MixedAllowLAN:     st.MixedAllowLAN,
	})
	if err != nil {
		return "", core.ControlEndpoint{}, err
	}
	if st.OverrideMixedPort {
		if err := core.ValidateConfig(c.rootCtx, binPath, runtimePath); err != nil {
			return "", core.ControlEndpoint{}, err
		}
	}
	return runtimePath, ep, nil
}

// StartCore validates and starts sing-box using the active subscription.
func (c *Controller) StartCore() error {
	snap := c.store.Snapshot()
	active, ok := c.store.ActiveSubscription()
	if !ok {
		err := errors.New("请先添加并启用一个订阅")
		c.setNotice("warn", err.Error())
		return err
	}
	paths := c.store.Paths()
	profilePath := paths.ProfilePath(active.ID)
	if _, err := os.Stat(profilePath); err != nil {
		// Try fetching once if no local config yet.
		c.setNotice("info", fmt.Sprintf("正在拉取订阅「%s」...", active.Name))
		res := c.updater.Update(c.rootCtx, active.ID)
		if res.Err != nil {
			c.setNotice("error", res.Err.Error())
			return res.Err
		}
	}

	binPath, err := core.ResolveActiveBinary(snap, paths)
	if err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	if err := core.ValidateConfig(c.rootCtx, binPath, profilePath); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	runtimePath, ep, err := c.prepareRuntimeConfigFor(binPath, profilePath, active.ID)
	if err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	if err := c.coreMgr.Start(binPath, runtimePath, paths.WorkDir()); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	c.attachProxyControl(ep, profilePath)
	_ = c.store.SetLastCoreRunning(true)
	c.setNotice("ok", fmt.Sprintf("sing-box 已启动（%s）", active.Name))
	return nil
}

// StopCore disables system proxy (if active), clears pre-exit auto-start flags,
// and stops the sing-box child process.
func (c *Controller) StopCore() error {
	_ = c.store.SetLastCoreRunning(false)
	_ = c.store.SetLastSysProxyEnabled(false)
	c.detachProxyControl()
	c.markOfflineGroupsDirty()
	if enabled, _ := c.sysProxy.Status(); enabled {
		if err := c.sysProxy.Disable(); err != nil {
			c.coreMgr.AppendAppLog("warn", fmt.Sprintf("停止内核前关闭系统代理失败: %v", err))
		} else {
			c.coreMgr.AppendAppLog("info", "停止 sing-box，已同步关闭系统代理")
		}
	}
	if err := c.coreMgr.Stop(); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	c.setNotice("info", "sing-box 已停止")
	return nil
}

// ReloadCore re-validates the active config and reloads sing-box safely.
func (c *Controller) ReloadCore() error {
	snap := c.store.Snapshot()
	active, ok := c.store.ActiveSubscription()
	if !ok {
		err := errors.New("当前无启用的订阅")
		c.setNotice("warn", err.Error())
		return err
	}
	paths := c.store.Paths()
	profilePath := paths.ProfilePath(active.ID)
	backupPath := paths.BackupPath(active.ID)
	binPath, err := core.ResolveActiveBinary(snap, paths)
	if err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	if err := core.ValidateConfig(c.rootCtx, binPath, profilePath); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	if err := c.reloadWithRuntimeConfig(binPath, active.ID, profilePath, backupPath); err != nil {
		if !c.coreMgr.IsRunning() {
			c.detachProxyControl()
			c.markOfflineGroupsDirty()
			_ = c.sysProxy.Disable()
		}
		c.setNotice("error", err.Error())
		return err
	}
	c.syncSystemProxyIfEnabled()
	c.setNotice("ok", fmt.Sprintf("已重载配置（%s）", active.Name))
	return nil
}

func (c *Controller) reloadProfileLockedSafe(profilePath, backupPath string) error {
	snap := c.store.Snapshot()
	paths := c.store.Paths()
	binPath, err := core.ResolveActiveBinary(snap, paths)
	if err != nil {
		return err
	}
	err = c.reloadWithRuntimeConfig(binPath, snap.ActiveSubID, profilePath, backupPath)
	if err != nil {
		if !c.coreMgr.IsRunning() {
			c.detachProxyControl()
			c.markOfflineGroupsDirty()
			_ = c.sysProxy.Disable()
		}
		return err
	}
	c.syncSystemProxyIfEnabled()
	return nil
}

func (c *Controller) reloadWithRuntimeConfig(binPath, subID, profilePath, backupPath string) error {
	workDir := c.store.Paths().WorkDir()
	runtimePath, ep, prepErr := c.prepareRuntimeConfigFor(binPath, profilePath, subID)
	if prepErr != nil {
		return prepErr
	}
	if err := c.coreMgr.Reload(binPath, runtimePath, "", workDir); err == nil {
		c.attachProxyControl(ep, profilePath)
		return nil
	} else {
		if backupPath == "" {
			return err
		}
		bakData, readErr := os.ReadFile(backupPath)
		if readErr != nil || len(strings.TrimSpace(string(bakData))) == 0 {
			return err
		}
		c.coreMgr.AppendAppLog("warn", fmt.Sprintf("新配置启动失败，正在回滚至上一可用配置: %v", err))
		if writeErr := config.AtomicWriteFile(profilePath, bakData, 0o600); writeErr != nil {
			return &core.RollbackError{Cause: err, RollbackErr: writeErr}
		}
		rbRuntime, rbEp, rbPrepErr := c.prepareRuntimeConfigFor(binPath, profilePath, subID)
		if rbPrepErr != nil {
			return &core.RollbackError{Cause: err, RollbackErr: rbPrepErr}
		}
		if rbStartErr := c.coreMgr.Reload(binPath, rbRuntime, "", workDir); rbStartErr != nil {
			return &core.RollbackError{Cause: err, RollbackErr: rbStartErr}
		}
		c.attachProxyControl(rbEp, profilePath)
		return &core.RollbackError{Cause: err}
	}
}

// SwitchSubscription activates subID and reloads sing-box if currently running.
func (c *Controller) SwitchSubscription(subID string) error {
	prevSnap := c.store.Snapshot()
	prevActiveID := prevSnap.ActiveSubID

	target, ok := c.store.GetSubscription(subID)
	if !ok {
		return fmt.Errorf("订阅不存在")
	}
	if err := c.store.SetActive(subID); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	c.invalidateProxyPreview()
	c.notifyChanged()

	if !c.coreMgr.IsRunning() {
		c.setNotice("info", fmt.Sprintf("已切换当前订阅为「%s」", target.Name))
		return nil
	}

	paths := c.store.Paths()
	profilePath := paths.ProfilePath(subID)
	if _, err := os.Stat(profilePath); err != nil {
		c.setNotice("info", fmt.Sprintf("正在拉取并校验「%s」...", target.Name))
		res := c.updater.Update(c.rootCtx, subID)
		if res.Err != nil {
			_ = c.store.SetActive(prevActiveID)
			c.invalidateProxyPreview()
			c.setNotice("error", fmt.Sprintf("切换失败，已保持原订阅: %v", res.Err))
			return res.Err
		}
		// If Update already triggered ReloadActive because subID became active, check state.
		if res.Reloaded {
			c.setNotice("ok", fmt.Sprintf("已切换并重载「%s」", target.Name))
			return nil
		}
	}

	binPath, err := core.ResolveActiveBinary(prevSnap, paths)
	if err != nil {
		_ = c.store.SetActive(prevActiveID)
		c.invalidateProxyPreview()
		c.setNotice("error", err.Error())
		return err
	}
	if err := core.ValidateConfig(c.rootCtx, binPath, profilePath); err != nil {
		_ = c.store.SetActive(prevActiveID)
		c.invalidateProxyPreview()
		c.setNotice("error", fmt.Sprintf("切换配置校验失败，已保留原订阅: %v", err))
		return err
	}

	var prevProfile string
	if prevActiveID != "" {
		prevProfile = paths.ProfilePath(prevActiveID)
	}
	runtimePath, ep, prepErr := c.prepareRuntimeConfigFor(binPath, profilePath, subID)
	if prepErr != nil {
		_ = c.store.SetActive(prevActiveID)
		c.invalidateProxyPreview()
		c.setNotice("error", prepErr.Error())
		return prepErr
	}
	if err := c.coreMgr.Start(binPath, runtimePath, paths.WorkDir()); err != nil {
		if prevProfile != "" {
			if rbRuntime, rbEp, rbPrepErr := c.prepareRuntimeConfigFor(binPath, prevProfile, prevActiveID); rbPrepErr == nil {
				if rbErr := c.coreMgr.Start(binPath, rbRuntime, paths.WorkDir()); rbErr == nil {
					_ = c.store.SetActive(prevActiveID)
					c.invalidateProxyPreview()
					c.attachProxyControl(rbEp, prevProfile)
					c.setNotice("error", fmt.Sprintf("新订阅启动失败，已回滚至原订阅: %v", err))
					return err
				}
			}
		}
		c.detachProxyControl()
		c.markOfflineGroupsDirty()
		_ = c.sysProxy.Disable()
		c.setNotice("error", fmt.Sprintf("切换订阅后启动失败: %v", err))
		return err
	}

	c.attachProxyControl(ep, profilePath)
	c.syncSystemProxyIfEnabled()
	c.setNotice("ok", fmt.Sprintf("已切换并重载「%s」", target.Name))
	return nil
}

// UpdateSubscription fetches, validates, and reloads (if active & changed) one subscription.
func (c *Controller) UpdateSubscription(subID string) sub.UpdateResult {
	c.setSubBusy(subID, true)
	defer c.setSubBusy(subID, false)
	return c.updater.Update(c.rootCtx, subID)
}

// UpdateAll updates every configured subscription sequentially.
func (c *Controller) UpdateAll() {
	c.mu.Lock()
	if c.updatingAll {
		c.mu.Unlock()
		return
	}
	c.updatingAll = true
	c.mu.Unlock()
	c.notifyChanged()

	defer func() {
		c.mu.Lock()
		c.updatingAll = false
		c.mu.Unlock()
		c.notifyChanged()
	}()

	snap := c.store.Snapshot()
	if len(snap.Subscriptions) == 0 {
		c.setNotice("info", "当前没有可更新的订阅")
		return
	}
	var okCount, errCount, changedCount int
	for _, s := range snap.Subscriptions {
		res := c.UpdateSubscription(s.ID)
		if res.Err != nil {
			errCount++
		} else {
			okCount++
			if res.Changed {
				changedCount++
			}
		}
	}
	if errCount > 0 {
		c.setNotice("warn", fmt.Sprintf("全部更新完成：成功 %d（变更 %d），失败 %d", okCount, changedCount, errCount))
	} else {
		c.setNotice("ok", fmt.Sprintf("全部订阅更新完成：共 %d 个（变更 %d 个）", okCount, changedCount))
	}
}

// ValidateSubscription runs `sing-box check` on the saved profile for subID.
func (c *Controller) ValidateSubscription(subID string) error {
	c.setSubBusy(subID, true)
	defer c.setSubBusy(subID, false)

	s, ok := c.store.GetSubscription(subID)
	name := subID
	if ok {
		name = s.Name
	}
	err := c.updater.ValidateSaved(c.rootCtx, subID)
	if err != nil {
		c.setNotice("error", fmt.Sprintf("「%s」校验失败: %v", name, err))
		return err
	}
	c.invalidateProxyPreview()
	c.setNotice("ok", fmt.Sprintf("「%s」sing-box check 校验通过", name))
	return nil
}

// ToggleSystemProxy toggles OS system proxy; enabling automatically starts
// sing-box if stopped so traffic is never sent to a dead proxy port.
func (c *Controller) ToggleSystemProxy() error {
	enabled, _ := c.sysProxy.Status()
	if enabled {
		if err := c.sysProxy.Disable(); err != nil {
			c.setNotice("error", err.Error())
			return err
		}
		_ = c.store.SetLastSysProxyEnabled(false)
		c.coreMgr.AppendAppLog("info", "已关闭系统代理")
		c.setNotice("info", "已关闭系统代理")
		return nil
	}

	ep, err := c.ResolveProxyEndpoint()
	if err != nil {
		c.setNotice("error", err.Error())
		return err
	}

	if !c.coreMgr.IsRunning() {
		if err := c.StartCore(); err != nil {
			return err
		}
		// Re-resolve in case StartCore just downloaded the active profile.
		if ep2, rerr := c.ResolveProxyEndpoint(); rerr == nil {
			ep = ep2
		}
	}

	if err := c.sysProxy.Enable(ep); err != nil {
		c.coreMgr.AppendAppLog("error", err.Error())
		c.setNotice("error", err.Error())
		return err
	}
	_ = c.store.SetLastSysProxyEnabled(true)
	c.coreMgr.AppendAppLog("info", fmt.Sprintf("已开启系统代理: %s (%s)", ep.Address(), ep.Type))
	c.setNotice("ok", fmt.Sprintf("系统代理已开启: %s", ep.Address()))
	return nil
}

func (c *Controller) syncSystemProxyIfEnabled() {
	enabled, current := c.sysProxy.Status()
	if !enabled {
		return
	}
	ep, err := c.ResolveProxyEndpoint()
	if err != nil {
		return
	}
	if ep != current {
		if err := c.sysProxy.Enable(ep); err != nil {
			c.coreMgr.AppendAppLog("warn", fmt.Sprintf("同步更新系统代理端口失败: %v", err))
		} else {
			c.coreMgr.AppendAppLog("info", fmt.Sprintf("已同步更新系统代理为 %s", ep.Address()))
		}
	}
}

// SetOpenAtLogin updates OS login autostart preference and refreshes UI/tray.
func (c *Controller) SetOpenAtLogin(on bool) error {
	c.mu.Lock()
	setFn := c.setOpenAtLoginFn
	c.mu.Unlock()

	if setFn == nil {
		return errors.New("未初始化开机自启控制")
	}
	if err := setFn(on); err != nil {
		c.setNotice("error", fmt.Sprintf("设置开机自启失败: %v", err))
		return err
	}
	if on {
		c.setNotice("ok", "已开启开机自动启动（将静默驻留托盘并拉起内核）")
	} else {
		c.setNotice("info", "已关闭开机自动启动")
	}
	return nil
}

// CheckBinary validates a custom or default sing-box binary path and returns its version.
func (c *Controller) CheckBinary(customPath string) (string, error) {
	binPath, err := core.ResolveBinary(customPath, c.store.Paths().ExeDir())
	if err != nil {
		return "", err
	}
	ver, err := core.CheckVersion(c.rootCtx, binPath)
	if err != nil {
		return "", fmt.Errorf("执行 sing-box version 失败: %w", err)
	}
	return fmt.Sprintf("%s (%s)", ver, binPath), nil
}

// CheckManagedCore checks the binary for coreID (or fallback external/auto binary when empty).
func (c *Controller) CheckManagedCore(coreID string) (string, error) {
	snap := c.store.Snapshot()
	snap.ActiveCoreID = coreID
	binPath, err := core.ResolveActiveBinary(snap, c.store.Paths())
	if err != nil {
		return "", err
	}
	ver, err := core.CheckVersion(c.rootCtx, binPath)
	if err != nil {
		return "", fmt.Errorf("执行 sing-box version 失败: %w", err)
	}
	if coreID != "" {
		if mc, ok := c.store.GetCore(coreID); ok && mc.Version != ver {
			mc.Version = ver
			if _, uerr := c.store.UpsertCore(mc); uerr == nil {
				c.notifyChanged()
			}
		}
	}
	return fmt.Sprintf("%s (%s)", ver, binPath), nil
}

// PickCoreBinaryFile opens the native OS file picker to select a local sing-box executable.
func (c *Controller) PickCoreBinaryFile() (string, error) {
	c.mu.Lock()
	fn := c.openFileDialogFn
	c.mu.Unlock()
	if fn == nil {
		return "", errors.New("当前环境不支持文件选择器")
	}
	var filters []mygo.FileFilter
	if runtime.GOOS == "windows" {
		filters = []mygo.FileFilter{{Name: "可执行文件 (*.exe)", Extensions: []string{"exe"}}}
	}
	return fn("选择 sing-box 内核可执行文件", filters)
}

// ImportLocalCore validates a local sing-box binary path and registers it as a reference entry
// without copying or owning the external file.
func (c *Controller) ImportLocalCore(rawPath, customName string) (config.ManagedCore, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return config.ManagedCore{}, errors.New("请先选择或输入内核文件路径")
	}
	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return config.ManagedCore{}, fmt.Errorf("解析文件路径失败: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return config.ManagedCore{}, fmt.Errorf("内核文件不存在或不可访问: %w", err)
	}
	if info.IsDir() {
		return config.ManagedCore{}, errors.New("请选择可执行文件而非目录")
	}
	ver, err := core.CheckVersion(c.rootCtx, absPath)
	if err != nil {
		return config.ManagedCore{}, fmt.Errorf("内核校验失败（无法执行 version）: %w", err)
	}
	name := strings.TrimSpace(customName)
	if name == "" {
		shortVer := strings.TrimSpace(strings.TrimPrefix(ver, "sing-box version"))
		if shortVer != "" {
			name = "sing-box " + shortVer
		} else {
			name = filepath.Base(absPath)
		}
	}
	saved, err := c.store.UpsertCore(config.ManagedCore{
		Name:        name,
		Version:     ver,
		Source:      config.CoreSourceImport,
		Path:        absPath,
		InstalledAt: time.Now(),
	})
	if err != nil {
		return config.ManagedCore{}, err
	}
	if c.store.Snapshot().ActiveCoreID == "" && !c.coreMgr.IsRunning() {
		if err := c.store.SetActiveCore(saved.ID); err == nil {
			c.coreMgr.AppendAppLog("info", fmt.Sprintf("已导入并自动启用内核「%s」", saved.Name))
			c.setNotice("ok", fmt.Sprintf("已导入并启用内核「%s」", saved.Name))
			return saved, nil
		}
	}
	c.coreMgr.AppendAppLog("info", fmt.Sprintf("已导入本地内核「%s」(%s)", saved.Name, absPath))
	c.setNotice("ok", fmt.Sprintf("已导入本地内核「%s」", saved.Name))
	return saved, nil
}

// UpdateCoreDownloadPrefs persists download proxy mode, mirror URL, and pre-release toggle
// only when at least one value actually changed.
func (c *Controller) UpdateCoreDownloadPrefs(proxyMode, mirrorURL string, includePre bool) error {
	trimmedMirror := strings.TrimSpace(mirrorURL)
	if strings.TrimSpace(proxyMode) == "" {
		proxyMode = config.CoreProxyInherit
	}
	st := c.store.Snapshot().Settings
	if st.CoreProxyMode == proxyMode && st.GitHubMirrorURL == trimmedMirror && st.CoreIncludePreRelease == includePre {
		return nil
	}
	st.CoreProxyMode = proxyMode
	st.GitHubMirrorURL = trimmedMirror
	st.CoreIncludePreRelease = includePre
	if err := c.store.UpdateSettings(st); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	c.setNotice("ok", "内核下载偏好已保存")
	return nil
}

func (c *Controller) resolveCoreProxyURL(mode string) (string, error) {
	snap := c.store.Snapshot()
	switch strings.TrimSpace(mode) {
	case config.CoreProxyDirect:
		return "", nil
	case config.CoreProxyActive:
		if !c.coreMgr.IsRunning() {
			return "", errors.New("当前 sing-box 未运行，无法走当前运行内核代理")
		}
		ep, err := c.ResolveProxyEndpoint()
		if err != nil {
			return "", fmt.Errorf("无法解析当前运行内核代理端口: %w", err)
		}
		scheme := "http"
		if strings.EqualFold(ep.Type, "socks") {
			scheme = "socks5"
		}
		return scheme + "://" + ep.Address(), nil
	default: // inherit
		return strings.TrimSpace(snap.Settings.GlobalProxyURL), nil
	}
}

// FetchCoreReleases lists platform-compatible SagerNet/sing-box releases from GitHub.
func (c *Controller) FetchCoreReleases(ctx context.Context, includePreRelease bool, proxyMode, mirrorURL string) ([]core.ReleaseInfo, error) {
	if strings.TrimSpace(mirrorURL) != "" {
		st := c.store.Snapshot().Settings
		st.GitHubMirrorURL = strings.TrimSpace(mirrorURL)
		if err := config.ValidateSettingsInput(st); err != nil {
			return nil, err
		}
	}
	proxyURL, err := c.resolveCoreProxyURL(proxyMode)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	rc := c.releaseClient
	c.mu.Unlock()
	return rc.FetchReleases(ctx, includePreRelease, proxyURL, mirrorURL)
}

// StartDownloadCore downloads, verifies, extracts, and registers a GitHub release asynchronously.
func (c *Controller) StartDownloadCore(rel core.ReleaseInfo, proxyMode, mirrorURL string) error {
	if strings.TrimSpace(mirrorURL) != "" {
		st := c.store.Snapshot().Settings
		st.GitHubMirrorURL = strings.TrimSpace(mirrorURL)
		if err := config.ValidateSettingsInput(st); err != nil {
			return err
		}
	}
	proxyURL, err := c.resolveCoreProxyURL(proxyMode)
	if err != nil {
		return err
	}

	c.mu.Lock()
	if c.dlState.Active {
		c.mu.Unlock()
		return errors.New("已有内核正在下载中，请等待完成或先取消")
	}
	dlCtx, cancel := context.WithCancel(c.rootCtx)
	c.dlCancel = cancel
	c.dlState = CoreDownloadState{
		Active: true,
		Tag:    rel.Tag,
		Total:  rel.Asset.Size,
		Stage:  "downloading",
	}
	rc := c.releaseClient
	c.mu.Unlock()
	c.notifyChanged()

	go func() {
		defer cancel()
		var lastNotify time.Time
		var lastStage string
		_, ver, sha, dlErr := rc.DownloadAndInstall(dlCtx, rel, c.store.Paths(), proxyURL, mirrorURL, func(p core.DownloadProgress) {
			stageChanged := p.Stage != lastStage
			if !stageChanged && time.Since(lastNotify) < 100*time.Millisecond {
				return
			}
			lastStage = p.Stage
			lastNotify = time.Now()
			c.mu.Lock()
			if c.dlState.Active {
				c.dlState.Downloaded = p.Downloaded
				c.dlState.Total = p.Total
				c.dlState.Stage = p.Stage
			}
			c.mu.Unlock()
			c.notifyChanged()
		})

		if dlErr != nil {
			msg := dlErr.Error()
			level := "error"
			if errors.Is(dlErr, context.Canceled) {
				msg = fmt.Sprintf("已取消下载内核 %s", rel.Tag)
				level = "info"
			} else {
				msg = fmt.Sprintf("下载内核 %s 失败: %v", rel.Tag, dlErr)
			}
			c.mu.Lock()
			c.dlCancel = nil
			c.dlState = CoreDownloadState{Err: msg}
			c.mu.Unlock()
			c.coreMgr.AppendAppLog(level, msg)
			c.setNotice(level, msg)
			return
		}

		saved, upsertErr := c.store.UpsertCore(config.ManagedCore{
			Name:        rel.Tag,
			Version:     ver,
			Tag:         rel.Tag,
			Source:      config.CoreSourceDownload,
			PreRelease:  rel.PreRelease,
			SHA256:      sha,
			InstalledAt: time.Now(),
		})
		if upsertErr != nil {
			msg := fmt.Sprintf("保存内核元数据失败: %v", upsertErr)
			c.mu.Lock()
			c.dlCancel = nil
			c.dlState = CoreDownloadState{Err: msg}
			c.mu.Unlock()
			c.setNotice("error", msg)
			return
		}

		autoActivated := false
		if c.store.Snapshot().ActiveCoreID == "" && !c.coreMgr.IsRunning() {
			if err := c.store.SetActiveCore(saved.ID); err == nil {
				autoActivated = true
			}
		}

		c.mu.Lock()
		c.dlCancel = nil
		c.dlState = CoreDownloadState{LastInstalledID: saved.ID}
		c.mu.Unlock()

		if autoActivated {
			c.coreMgr.AppendAppLog("info", fmt.Sprintf("已下载并自动启用内核 %s (%s)", saved.Tag, ver))
			c.setNotice("ok", fmt.Sprintf("内核 %s 已下载校验并自动启用", saved.Tag))
		} else {
			c.coreMgr.AppendAppLog("info", fmt.Sprintf("内核 %s 已下载并校验完成 (%s)", saved.Tag, ver))
			c.setNotice("ok", fmt.Sprintf("内核 %s 下载完成，可点击「立即启用」切换", saved.Tag))
		}
	}()
	return nil
}

// CancelCoreDownload cancels an ongoing kernel release download if any.
func (c *Controller) CancelCoreDownload() {
	c.mu.Lock()
	cancel := c.dlCancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SwitchCore activates coreID (or "" for external/auto lookup). When sing-box is
// running, it validates the active config with the target binary first and rolls
// back automatically if starting the new binary fails.
func (c *Controller) SwitchCore(coreID string) error {
	snap := c.store.Snapshot()
	paths := c.store.Paths()

	targetLabel := "自动查找 / 外部路径"
	if coreID != "" {
		mc, ok := c.store.GetCore(coreID)
		if !ok {
			err := errors.New("目标内核条目不存在")
			c.setNotice("error", err.Error())
			return err
		}
		targetLabel = mc.Name
	}

	targetSnap := snap
	targetSnap.ActiveCoreID = coreID
	targetBin, err := core.ResolveActiveBinary(targetSnap, paths)
	if err != nil {
		c.setNotice("error", err.Error())
		return err
	}

	if !c.coreMgr.IsRunning() {
		if err := c.store.SetActiveCore(coreID); err != nil {
			c.setNotice("error", err.Error())
			return err
		}
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("已切换当前内核为「%s」", targetLabel))
		c.setNotice("ok", fmt.Sprintf("已切换内核为「%s」", targetLabel))
		return nil
	}

	if snap.ActiveSubID == "" {
		err := errors.New("当前没有启用的订阅配置，无法校验目标内核")
		c.setNotice("error", err.Error())
		return err
	}
	profilePath := paths.ProfilePath(snap.ActiveSubID)
	if err := core.ValidateConfig(c.rootCtx, targetBin, profilePath); err != nil {
		msg := fmt.Sprintf("目标内核「%s」配置校验失败，已保持原内核: %v", targetLabel, err)
		c.coreMgr.AppendAppLog("error", msg)
		c.setNotice("error", msg)
		return err
	}

	prevBin := c.coreMgr.Snapshot().BinaryPath
	newRuntime, newEp, prepErr := c.prepareRuntimeConfigFor(targetBin, profilePath, snap.ActiveSubID)
	if prepErr != nil {
		c.setNotice("error", prepErr.Error())
		return prepErr
	}
	if err := c.coreMgr.Reload(targetBin, newRuntime, "", paths.WorkDir()); err != nil {
		rolledBack := false
		if prevBin != "" && filepath.Clean(prevBin) != filepath.Clean(targetBin) {
			c.coreMgr.AppendAppLog("warn", fmt.Sprintf("切换内核启动失败，正在回滚至上一内核: %v", err))
			if rbRuntime, rbEp, rbPrepErr := c.prepareRuntimeConfigFor(prevBin, profilePath, snap.ActiveSubID); rbPrepErr == nil {
				if rbErr := c.coreMgr.Reload(prevBin, rbRuntime, "", paths.WorkDir()); rbErr == nil {
					rolledBack = true
					c.attachProxyControl(rbEp, profilePath)
				}
			}
		}
		if !c.coreMgr.IsRunning() {
			c.detachProxyControl()
			c.markOfflineGroupsDirty()
			_ = c.sysProxy.Disable()
		}
		if rolledBack {
			msg := fmt.Sprintf("切换至「%s」启动失败，已自动回滚至原内核: %v", targetLabel, err)
			c.coreMgr.AppendAppLog("error", msg)
			c.setNotice("error", msg)
		} else {
			msg := fmt.Sprintf("切换内核「%s」失败: %v", targetLabel, err)
			c.coreMgr.AppendAppLog("error", msg)
			c.setNotice("error", msg)
		}
		return err
	}

	c.attachProxyControl(newEp, profilePath)
	if err := c.store.SetActiveCore(coreID); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	c.syncSystemProxyIfEnabled()
	c.coreMgr.AppendAppLog("info", fmt.Sprintf("已平滑切换并重启至内核「%s」", targetLabel))
	c.setNotice("ok", fmt.Sprintf("已切换至内核「%s」并完成重启", targetLabel))
	return nil
}

// DeleteCore deletes a non-running managed core entry. Downloaded cores also have
// their data/cores/<tag>/ directory removed; imported entries never delete the source file.
func (c *Controller) DeleteCore(coreID string) error {
	snap := c.store.Snapshot()
	target, ok := c.store.GetCore(coreID)
	if !ok {
		err := errors.New("内核条目不存在")
		c.setNotice("error", err.Error())
		return err
	}
	paths := c.store.Paths()
	targetPath := config.ResolveManagedCorePath(paths, target)
	if c.coreMgr.IsRunning() {
		coreSnap := c.coreMgr.Snapshot()
		if snap.ActiveCoreID == coreID || (coreSnap.BinaryPath != "" && targetPath != "" && filepath.Clean(coreSnap.BinaryPath) == filepath.Clean(targetPath)) {
			err := errors.New("该内核正在运行中，请先切换至其他内核或停止运行后再删除")
			c.setNotice("warn", err.Error())
			return err
		}
	}

	deleted, err := c.store.DeleteCore(coreID)
	if err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	if deleted.Source == config.CoreSourceDownload && deleted.Tag != "" {
		if rmErr := os.RemoveAll(paths.CoreDir(deleted.Tag)); rmErr != nil {
			c.coreMgr.AppendAppLog("warn", fmt.Sprintf("移除内核目录失败 (%s): %v", paths.CoreDir(deleted.Tag), rmErr))
		}
	}
	c.mu.Lock()
	if c.dlState.LastInstalledID == coreID {
		c.dlState.LastInstalledID = ""
	}
	c.mu.Unlock()
	if deleted.Source == config.CoreSourceDownload {
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("已删除托管内核「%s」及其目录", deleted.Name))
		c.setNotice("info", fmt.Sprintf("已删除内核「%s」", deleted.Name))
	} else {
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("已从列表移除本地导入内核「%s」（原文件保留）", deleted.Name))
		c.setNotice("info", fmt.Sprintf("已移除「%s」（原文件未删除）", deleted.Name))
	}
	return nil
}

// ReprocessSubscription re-runs preprocessing on cached raw data for subID without re-fetching.
func (c *Controller) ReprocessSubscription(subID string) sub.UpdateResult {
	c.setSubBusy(subID, true)
	defer c.setSubBusy(subID, false)
	return c.updater.ReprocessSaved(c.rootCtx, subID)
}

// TestPreprocessCommand runs cmdLine against the cached raw/profile payload for subID
// (or a minimal sample JSON when none is available) and checks the resulting output.
func (c *Controller) TestPreprocessCommand(subID, cmdLine string) (string, error) {
	trimmed := strings.TrimSpace(cmdLine)
	if trimmed == "" {
		return "", errors.New("请先输入预处理命令")
	}
	snap := c.store.Snapshot()
	paths := c.store.Paths()

	var (
		subName     string
		profilePath string
		input       []byte
		sourceLabel = "示例配置"
	)
	if subID != "" {
		if s, ok := c.store.GetSubscription(subID); ok {
			subName = s.Name
		}
		profilePath = paths.ProfilePath(subID)
		if data, err := os.ReadFile(paths.RawProfilePath(subID)); err == nil {
			input = data
			sourceLabel = "当前订阅原始缓存"
		} else if data, err := os.ReadFile(profilePath); err == nil {
			input = data
			sourceLabel = "当前订阅本地配置"
		}
	}
	if len(input) == 0 {
		input = []byte(`{"log":{"level":"info"},"inbounds":[{"type":"mixed","listen":"127.0.0.1","listen_port":7890}],"outbounds":[{"type":"direct","tag":"direct"}]}`)
	}

	ppRes, err := core.RunPreprocess(c.rootCtx, trimmed, input, core.PreprocessContext{
		WorkDir:     paths.DataDir(),
		SubID:       subID,
		SubName:     subName,
		ProfilePath: profilePath,
	})
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp("", "boxarchive-pptest-*.json")
	if err != nil {
		return "", fmt.Errorf("创建校验临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(ppRes.Output); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	checkLabel := "JSON 校验通过"
	if binPath, berr := core.ResolveActiveBinary(snap, paths); berr == nil {
		if cerr := core.ValidateConfig(c.rootCtx, binPath, tmpPath); cerr != nil {
			return "", cerr
		}
		checkLabel = "sing-box check 通过"
	} else {
		var obj map[string]any
		if jerr := json.Unmarshal(ppRes.Output, &obj); jerr != nil {
			return "", fmt.Errorf("输出不是有效的 JSON 对象: %w", jerr)
		}
	}

	return fmt.Sprintf("预处理并%s（耗时 %dms，输出 %.1f KB，基于%s）",
		checkLabel, ppRes.Duration.Milliseconds(), float64(len(ppRes.Output))/1024.0, sourceLabel), nil
}

// SaveSubscription creates or updates a subscription, optionally triggering an immediate update.
func (c *Controller) SaveSubscription(subCfg config.Subscription, updateNow bool) (config.Subscription, error) {
	var (
		prev      config.Subscription
		hadPrev   bool
		ppChanged bool
	)
	if subCfg.ID != "" {
		prev, hadPrev = c.store.GetSubscription(subCfg.ID)
	}
	saved, err := c.store.UpsertSubscription(subCfg)
	if err != nil {
		return config.Subscription{}, err
	}
	if hadPrev {
		ppChanged = prev.PreprocessMode != saved.PreprocessMode ||
			strings.TrimSpace(prev.PreprocessCmd) != strings.TrimSpace(saved.PreprocessCmd)
	}
	c.invalidateProxyPreview()
	c.setNotice("ok", fmt.Sprintf("已保存订阅「%s」", saved.Name))
	if updateNow {
		go c.UpdateSubscription(saved.ID)
	} else if ppChanged && c.hasLocalSubSource(saved.ID) {
		go c.ReprocessSubscription(saved.ID)
	}
	return saved, nil
}

func (c *Controller) hasLocalSubSource(subID string) bool {
	if subID == "" {
		return false
	}
	paths := c.store.Paths()
	if _, err := os.Stat(paths.RawProfilePath(subID)); err == nil {
		return true
	}
	_, err := os.Stat(paths.ProfilePath(subID))
	return err == nil
}

// DeleteSubscription removes a subscription; if active and running, stops core first.
func (c *Controller) DeleteSubscription(subID string) error {
	snap := c.store.Snapshot()
	wasActive := snap.ActiveSubID == subID
	if wasActive && c.coreMgr.IsRunning() {
		_ = c.StopCore()
	}
	if err := c.store.DeleteSubscription(subID); err != nil {
		c.setNotice("error", err.Error())
		return err
	}
	c.invalidateProxyPreview()
	c.setNotice("info", "已删除订阅")
	return nil
}

// SaveSettings validates and persists settings, refreshing proxy/UI and smoothly
// applying preprocess or mixed-port overrides when changed.
func (c *Controller) SaveSettings(st config.Settings) error {
	prev := c.store.Snapshot().Settings
	if err := c.store.UpdateSettings(st); err != nil {
		return err
	}
	preprocessChanged := strings.TrimSpace(prev.PreprocessCmd) != strings.TrimSpace(st.PreprocessCmd)
	mixedChanged := prev.OverrideMixedPort != st.OverrideMixedPort ||
		prev.MixedListenPort != st.MixedListenPort ||
		prev.MixedAllowLAN != st.MixedAllowLAN

	c.mu.Lock()
	hook := c.onSettingsSaved
	c.mu.Unlock()
	if hook != nil {
		hook(st)
	}
	c.invalidateProxyPreview()
	c.syncSystemProxyIfEnabled()
	c.setNotice("ok", "设置已保存")

	if preprocessChanged || mixedChanged {
		go c.applyOverrideSettingsAsync(preprocessChanged, mixedChanged)
	}
	return nil
}

func (c *Controller) applyOverrideSettingsAsync(preprocessChanged, mixedChanged bool) {
	active, ok := c.store.ActiveSubscription()
	if !ok {
		return
	}
	inheritsGlobal := active.PreprocessMode == "" || active.PreprocessMode == config.PreprocessModeInherit
	if preprocessChanged && inheritsGlobal && c.hasLocalSubSource(active.ID) {
		res := c.ReprocessSubscription(active.ID)
		if res.Err != nil {
			return
		}
		if !res.Reloaded && mixedChanged && c.coreMgr.IsRunning() {
			_ = c.ReloadCore()
		}
		return
	}
	if mixedChanged && c.coreMgr.IsRunning() {
		_ = c.ReloadCore()
	}
}

// ShowMainWindow reveals and focuses the main window, lazily creating it if closed.
func (c *Controller) ShowMainWindow() {
	mygo.RunOnMain(func() {
		c.mu.Lock()
		w := c.win
		factory := c.winFactory
		c.mu.Unlock()

		if w == nil && factory != nil {
			w = factory()
		}
		if w == nil {
			return
		}
		w.Restore()
		w.Show()
		w.Focus()
		c.notifyChanged()
	})
}

// HideMainWindow closes the main window to release UI/GPU resources while
// keeping the process alive in the system tray.
func (c *Controller) HideMainWindow() {
	mygo.RunOnMain(func() {
		c.mu.Lock()
		w := c.win
		c.mu.Unlock()
		if w == nil {
			return
		}
		w.Close()
	})
}

// ToggleMainWindow toggles main window creation/closure from tray clicks.
func (c *Controller) ToggleMainWindow() {
	mygo.RunOnMain(func() {
		c.mu.Lock()
		w := c.win
		c.mu.Unlock()

		if w != nil {
			if w.IsVisible() {
				w.Close()
			} else {
				w.Restore()
				w.Show()
				w.Focus()
				c.notifyChanged()
			}
			return
		}
		c.ShowMainWindow()
	})
}

func (c *Controller) handleUpdateResult(res sub.UpdateResult) {
	if res.Changed || res.RolledBack {
		c.invalidateProxyPreview()
	}
	switch {
	case res.RolledBack:
		c.coreMgr.AppendAppLog("error", fmt.Sprintf("订阅「%s」重载失败并已回滚: %v", res.SubName, res.Err))
		c.setNotice("error", fmt.Sprintf("「%s」新配置启动失败，已回滚至上一可用版本", res.SubName))
	case res.Err != nil:
		c.coreMgr.AppendAppLog("error", fmt.Sprintf("订阅「%s」更新失败: %v", res.SubName, res.Err))
		c.setNotice("error", fmt.Sprintf("「%s」更新失败: %v", res.SubName, res.Err))
	case res.Reloaded:
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("订阅「%s」已更新校验并完成重载", res.SubName))
		c.setNotice("ok", fmt.Sprintf("「%s」已更新并重载 sing-box", res.SubName))
	case res.Changed:
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("订阅「%s」配置已更新并通过校验", res.SubName))
		c.setNotice("ok", fmt.Sprintf("「%s」已更新并通过校验", res.SubName))
	default:
		c.coreMgr.AppendAppLog("info", fmt.Sprintf("订阅「%s」校验通过（内容无变化，跳过重载）", res.SubName))
		c.setNotice("info", fmt.Sprintf("「%s」无变化，已跳过重载", res.SubName))
	}
}

func (c *Controller) setSubBusy(subID string, busy bool) {
	c.mu.Lock()
	if busy {
		c.busySubIDs[subID] = true
	} else {
		delete(c.busySubIDs, subID)
	}
	c.mu.Unlock()
	c.notifyChanged()
}

func (c *Controller) setNotice(level, msg string) {
	c.mu.Lock()
	c.noticeSeq++
	c.notice = Notice{
		ID:      c.noticeSeq,
		Level:   level,
		Message: msg,
		Time:    time.Now(),
	}
	c.mu.Unlock()
	c.notifyChanged()
}

func (c *Controller) invalidateProxyPreview() {
	c.mu.Lock()
	c.previewDirty = true
	c.offlineGroupsDirty = true
	c.mu.Unlock()
}

func (c *Controller) markOfflineGroupsDirty() {
	c.mu.Lock()
	c.offlineGroupsDirty = true
	c.mu.Unlock()
}

func (c *Controller) detachProxyControl() {
	c.mu.Lock()
	cancel := c.proxyCancel
	client := c.proxyClient
	c.proxyCancel = nil
	c.proxyClient = nil
	c.proxyGen++
	c.proxyBaselines = make(map[string]time.Time)
	c.proxyBatchNodes = make(map[string]bool)
	c.proxyState.Mode = core.ControlModeNone
	c.proxyState.Offline = true
	c.proxyState.TestingGroup = ""
	c.proxyState.TestingNodes = make(map[string]bool)
	c.proxyState.LastError = ""
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if client != nil {
		client.Close()
	}
}

func (c *Controller) attachProxyControl(ep core.ControlEndpoint, profilePath string) {
	c.detachProxyControl()
	if ep.Mode == core.ControlModeNone || ep.Addr == "" {
		return
	}

	seedGroups, _ := core.ParseOfflineProxyGroups(profilePath)
	ctx, cancel := context.WithCancel(c.rootCtx)
	client := core.NewProxyClient(ep)

	c.mu.Lock()
	c.proxyGen++
	gen := c.proxyGen
	c.proxyClient = client
	c.proxyCancel = cancel
	c.offlineGroupsDirty = false
	c.proxyBaselines = make(map[string]time.Time)
	c.proxyBatchNodes = make(map[string]bool)
	c.proxyState = ProxyState{
		Mode:         ep.Mode,
		Offline:      false,
		Groups:       seedGroups,
		TestingNodes: make(map[string]bool),
		UpdatedAt:    time.Now(),
	}
	c.mu.Unlock()
	c.notifyChanged()

	switch ep.Mode {
	case core.ControlModeSingBoxAPI:
		go c.runNativeGroupStream(ctx, gen, client)
	case core.ControlModeClashAPI:
		go c.runInitialClashFetch(ctx, gen, client)
	}
}

func (c *Controller) runNativeGroupStream(ctx context.Context, gen uint64, client *core.ProxyClient) {
	backoff := 300 * time.Millisecond
	started := time.Now()
	for ctx.Err() == nil {
		err := client.SubscribeGroups(ctx, func(groups []core.ProxyGroup) {
			backoff = 300 * time.Millisecond
			c.applyLiveGroups(gen, groups)
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil && time.Since(started) > 2*time.Second {
			c.mu.Lock()
			if gen == c.proxyGen {
				c.proxyState.LastError = err.Error()
			}
			c.mu.Unlock()
			c.notifyChanged()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 3*time.Second {
			backoff *= 2
			if backoff > 3*time.Second {
				backoff = 3 * time.Second
			}
		}
	}
}

func (c *Controller) runInitialClashFetch(ctx context.Context, gen uint64, client *core.ProxyClient) {
	var lastErr error
	for attempt := 0; attempt < 6 && ctx.Err() == nil; attempt++ {
		groups, err := client.FetchClashGroups(ctx)
		if err == nil {
			c.applyLiveGroups(gen, groups)
			return
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	if ctx.Err() != nil || lastErr == nil {
		return
	}
	c.mu.Lock()
	if gen == c.proxyGen {
		c.proxyState.LastError = lastErr.Error()
	}
	c.mu.Unlock()
	c.notifyChanged()
}

func (c *Controller) applyLiveGroups(gen uint64, groups []core.ProxyGroup) {
	c.mu.Lock()
	if gen != c.proxyGen {
		c.mu.Unlock()
		return
	}
	// Clear native API spinners when urlTestTime advances for a tested node.
	if len(c.proxyBaselines) > 0 {
		for _, g := range groups {
			for _, item := range g.Items {
				base, waiting := c.proxyBaselines[item.Tag]
				if !waiting {
					continue
				}
				if !item.DelayTime.IsZero() && item.DelayTime.After(base) {
					delete(c.proxyBaselines, item.Tag)
					delete(c.proxyState.TestingNodes, item.Tag)
					delete(c.proxyBatchNodes, item.Tag)
				}
			}
		}
		if c.proxyState.TestingGroup != "" && len(c.proxyBatchNodes) == 0 {
			c.proxyState.TestingGroup = ""
		}
	}
	c.proxyState.Groups = cloneProxyGroups(groups)
	c.proxyState.Offline = false
	c.proxyState.LastError = ""
	c.proxyState.UpdatedAt = time.Now()
	c.mu.Unlock()
	c.notifyChanged()
}

// RefreshProxies reloads proxy groups from the active backend or disk preview.
func (c *Controller) RefreshProxies() error {
	if !c.coreMgr.IsRunning() {
		c.markOfflineGroupsDirty()
		c.notifyChanged()
		return nil
	}
	c.mu.Lock()
	client := c.proxyClient
	gen := c.proxyGen
	c.mu.Unlock()
	if client == nil {
		return errors.New("控制 API 尚未就绪")
	}
	ep := client.Endpoint()
	if ep.Mode == core.ControlModeClashAPI {
		groups, err := client.FetchClashGroups(c.rootCtx)
		if err != nil {
			c.mu.Lock()
			if gen == c.proxyGen {
				c.proxyState.LastError = err.Error()
			}
			c.mu.Unlock()
			c.setNotice("error", err.Error())
			return err
		}
		c.applyLiveGroups(gen, groups)
		return nil
	}
	c.notifyChanged()
	return nil
}

// SelectProxyOutbound switches the active member of a selector group with optimistic UI feedback.
func (c *Controller) SelectProxyOutbound(groupTag, outboundTag string) error {
	if !c.coreMgr.IsRunning() {
		err := errors.New("内核未运行，无法切换节点")
		c.setNotice("warn", err.Error())
		return err
	}
	c.mu.Lock()
	client := c.proxyClient
	gen := c.proxyGen
	prevSelected := ""
	found := false
	for i := range c.proxyState.Groups {
		if c.proxyState.Groups[i].Tag == groupTag {
			prevSelected = c.proxyState.Groups[i].Selected
			c.proxyState.Groups[i].Selected = outboundTag
			found = true
			break
		}
	}
	c.mu.Unlock()
	if client == nil {
		err := errors.New("控制 API 尚未就绪")
		c.setNotice("warn", err.Error())
		return err
	}
	if found {
		c.notifyChanged()
	}

	if err := client.SelectOutbound(c.rootCtx, groupTag, outboundTag); err != nil {
		if found {
			c.mu.Lock()
			if gen == c.proxyGen {
				for i := range c.proxyState.Groups {
					if c.proxyState.Groups[i].Tag == groupTag {
						c.proxyState.Groups[i].Selected = prevSelected
						break
					}
				}
				c.proxyState.LastError = err.Error()
			}
			c.mu.Unlock()
		}
		c.setNotice("error", fmt.Sprintf("切换节点失败: %v", err))
		return err
	}
	c.setNotice("ok", fmt.Sprintf("已切换「%s」→ %s", groupTag, outboundTag))
	return nil
}

// TestProxyNodeDelay tests latency for a single node/member tag.
func (c *Controller) TestProxyNodeDelay(nodeTag string) {
	if !c.coreMgr.IsRunning() || strings.TrimSpace(nodeTag) == "" {
		return
	}
	st := c.store.Snapshot().Settings
	testURL := st.DelayTestURL
	if testURL == "" {
		testURL = config.DefaultDelayTestURL
	}
	timeoutMs := st.DelayTestTimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = config.DefaultDelayTestTimeout
	}

	c.mu.Lock()
	client := c.proxyClient
	gen := c.proxyGen
	if client == nil {
		c.mu.Unlock()
		return
	}
	if c.proxyState.TestingNodes == nil {
		c.proxyState.TestingNodes = make(map[string]bool)
	}
	c.proxyState.TestingNodes[nodeTag] = true
	baseTime := latestDelayTimeForLocked(c.proxyState.Groups, nodeTag)
	if client.Endpoint().Mode == core.ControlModeSingBoxAPI {
		c.proxyBaselines[nodeTag] = baseTime
	}
	c.mu.Unlock()
	c.notifyChanged()

	ep := client.Endpoint()
	go func() {
		if ep.Mode == core.ControlModeSingBoxAPI {
			err := client.TriggerNativeURLTest(c.rootCtx, nodeTag)
			if err != nil {
				c.finishNativeDelayBatch(gen, "", []string{nodeTag}, true, err.Error())
				return
			}
			wait := time.Duration(timeoutMs+2500) * time.Millisecond
			if wait < 7*time.Second {
				wait = 7 * time.Second
			}
			time.AfterFunc(wait, func() {
				c.finishNativeDelayBatch(gen, "", []string{nodeTag}, true, "")
			})
			return
		}

		delay, err := client.TestClashNodeDelay(c.rootCtx, nodeTag, testURL, timeoutMs)
		if err != nil {
			delay = -1
		}
		c.mu.Lock()
		if gen == c.proxyGen {
			delete(c.proxyState.TestingNodes, nodeTag)
			applyNodeDelayToGroupsLocked(c.proxyState.Groups, nodeTag, delay, time.Now())
		}
		c.mu.Unlock()
		c.notifyChanged()
	}()
}

// TestProxyGroupDelay tests latency for all member nodes in groupTag.
func (c *Controller) TestProxyGroupDelay(groupTag string) {
	if !c.coreMgr.IsRunning() || strings.TrimSpace(groupTag) == "" {
		return
	}
	st := c.store.Snapshot().Settings
	testURL := st.DelayTestURL
	if testURL == "" {
		testURL = config.DefaultDelayTestURL
	}
	timeoutMs := st.DelayTestTimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = config.DefaultDelayTestTimeout
	}

	c.mu.Lock()
	client := c.proxyClient
	gen := c.proxyGen
	if client == nil {
		c.mu.Unlock()
		return
	}
	var tags []string
	seen := make(map[string]struct{})
	for _, g := range c.proxyState.Groups {
		if g.Tag != groupTag {
			continue
		}
		for _, item := range g.Items {
			if _, dup := seen[item.Tag]; dup {
				continue
			}
			seen[item.Tag] = struct{}{}
			tags = append(tags, item.Tag)
		}
		break
	}
	if len(tags) == 0 {
		c.mu.Unlock()
		return
	}
	if c.proxyState.TestingNodes == nil {
		c.proxyState.TestingNodes = make(map[string]bool)
	}
	c.proxyState.TestingGroup = groupTag
	c.proxyBatchNodes = make(map[string]bool, len(tags))
	isNative := client.Endpoint().Mode == core.ControlModeSingBoxAPI
	for _, tag := range tags {
		c.proxyState.TestingNodes[tag] = true
		c.proxyBatchNodes[tag] = true
		if isNative {
			c.proxyBaselines[tag] = latestDelayTimeForLocked(c.proxyState.Groups, tag)
		}
	}
	c.mu.Unlock()
	c.notifyChanged()

	ep := client.Endpoint()
	go func() {
		if ep.Mode == core.ControlModeSingBoxAPI {
			err := client.TriggerNativeURLTest(c.rootCtx, groupTag)
			if err != nil {
				c.finishNativeDelayBatch(gen, groupTag, tags, true, err.Error())
				return
			}
			wait := time.Duration(timeoutMs+4000) * time.Millisecond
			if wait < 10*time.Second {
				wait = 10 * time.Second
			}
			time.AfterFunc(wait, func() {
				c.finishNativeDelayBatch(gen, groupTag, tags, true, "")
			})
			return
		}

		client.TestClashGroupDelays(c.rootCtx, tags, testURL, timeoutMs, func(tag string, delayMs int, err error) {
			if err != nil {
				delayMs = -1
			}
			c.mu.Lock()
			if gen == c.proxyGen {
				delete(c.proxyState.TestingNodes, tag)
				delete(c.proxyBatchNodes, tag)
				applyNodeDelayToGroupsLocked(c.proxyState.Groups, tag, delayMs, time.Now())
			}
			c.mu.Unlock()
			c.notifyChanged()
		})
		c.mu.Lock()
		if gen == c.proxyGen {
			for _, tag := range tags {
				delete(c.proxyState.TestingNodes, tag)
				delete(c.proxyBatchNodes, tag)
			}
			if c.proxyState.TestingGroup == groupTag {
				c.proxyState.TestingGroup = ""
			}
		}
		c.mu.Unlock()
		c.notifyChanged()
	}()
}

func (c *Controller) finishNativeDelayBatch(gen uint64, groupTag string, tags []string, markTimeout bool, errMsg string) {
	changed := false
	c.mu.Lock()
	if gen == c.proxyGen {
		for _, tag := range tags {
			_, stillWaiting := c.proxyBaselines[tag]
			if stillWaiting {
				delete(c.proxyBaselines, tag)
				delete(c.proxyState.TestingNodes, tag)
				delete(c.proxyBatchNodes, tag)
				if markTimeout {
					applyNodeDelayToGroupsLocked(c.proxyState.Groups, tag, -1, time.Time{})
				}
				changed = true
			}
		}
		if groupTag != "" && c.proxyState.TestingGroup == groupTag {
			c.proxyState.TestingGroup = ""
			changed = true
		}
		if errMsg != "" {
			c.proxyState.LastError = errMsg
			changed = true
		}
	}
	c.mu.Unlock()
	if changed {
		if errMsg != "" {
			c.setNotice("error", fmt.Sprintf("测速失败: %s", errMsg))
		} else {
			c.notifyChanged()
		}
	}
}

func latestDelayTimeForLocked(groups []core.ProxyGroup, tag string) time.Time {
	var best time.Time
	for _, g := range groups {
		for _, item := range g.Items {
			if item.Tag == tag && item.DelayTime.After(best) {
				best = item.DelayTime
			}
		}
	}
	return best
}

func applyNodeDelayToGroupsLocked(groups []core.ProxyGroup, tag string, delayMs int, ts time.Time) {
	for i := range groups {
		for j := range groups[i].Items {
			if groups[i].Items[j].Tag == tag {
				groups[i].Items[j].DelayMs = delayMs
				if !ts.IsZero() {
					groups[i].Items[j].DelayTime = ts
				}
			}
		}
	}
}

func cloneProxyState(src ProxyState) ProxyState {
	dst := ProxyState{
		Mode:         src.Mode,
		Offline:      src.Offline,
		Groups:       cloneProxyGroups(src.Groups),
		TestingGroup: src.TestingGroup,
		LastError:    src.LastError,
		UpdatedAt:    src.UpdatedAt,
		TestingNodes: make(map[string]bool, len(src.TestingNodes)),
	}
	for k, v := range src.TestingNodes {
		dst.TestingNodes[k] = v
	}
	return dst
}

func cloneProxyGroups(src []core.ProxyGroup) []core.ProxyGroup {
	if len(src) == 0 {
		return nil
	}
	dst := make([]core.ProxyGroup, len(src))
	for i, g := range src {
		dst[i] = g
		if len(g.Items) > 0 {
			dst[i].Items = make([]core.ProxyItem, len(g.Items))
			copy(dst[i].Items, g.Items)
		}
	}
	return dst
}

func (c *Controller) scheduleLogInvalidate() {
	if !c.logsVisible.Load() || !c.HasOpenWindow() {
		return
	}
	if !c.logNotifyPending.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(250*time.Millisecond, func() {
		c.logNotifyPending.Store(false)
		if !c.logsVisible.Load() {
			return
		}
		c.mu.Lock()
		w := c.win
		c.mu.Unlock()
		if w != nil {
			w.Invalidate()
		}
	})
}

func (c *Controller) notifyChanged() {
	c.mu.Lock()
	w := c.win
	tm := c.trayMgr
	cbs := make([]func(), 0, len(c.onChange))
	for _, fn := range c.onChange {
		if fn != nil {
			cbs = append(cbs, fn)
		}
	}
	c.mu.Unlock()

	for _, fn := range cbs {
		fn()
	}
	if w != nil {
		w.Invalidate()
	}
	if tm != nil {
		tm.ScheduleRefresh()
	}
}
