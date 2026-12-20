package ui

import (
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
	"boxarchive/internal/config"
	"boxarchive/internal/core"
)

type subModalState struct {
	Open           bool
	EditingID      string
	Name           string
	URL            string
	AutoUpdate     bool
	IntervalText   string
	UserAgent      string
	ProxyMode      string
	ProxyURL       string
	PreprocessMode string
	PreprocessCmd  string
	UpdateNow      bool
	Err            string
}

type deleteModalState struct {
	Open    bool
	SubID   string
	SubName string
}

type coreReleasesModalState struct {
	Open        bool
	ProxyMode   string
	MirrorURL   string
	MirrorDirty bool
	IncludePre  bool
	ActionErr   string
}

type coreImportModalState struct {
	Open    bool
	Path    string
	Name    string
	Picking bool
	Loading bool
	Err     string
}

type coreDeleteModalState struct {
	Open   bool
	CoreID string
	Name   string
	Source string
	Tag    string
}

// AppView holds the UI-thread view state and renders the native BoxArchive window.
type AppView struct {
	ctrl *app.Controller

	activeTab    NavTab
	lastNoticeID uint64

	subModal subModalState
	delModal deleteModalState

	coreRelModal    coreReleasesModalState
	coreImportModal coreImportModalState
	coreDelModal    coreDeleteModalState

	coreImportMu         sync.Mutex
	coreImportPickDone   bool
	coreImportPickPath   string
	coreImportPickErr    string
	coreImportSubmitDone bool
	coreImportSubmitErr  string
	releasesMu           sync.Mutex
	releasesLoad         bool
	releasesDone         bool
	releasesErr          string
	releasesList         []core.ReleaseInfo

	coreCheckMu      sync.Mutex
	coreCheckLoading bool
	coreCheckTarget  string
	coreCheckOK      string
	coreCheckErr     string

	logsAutoScroll bool
	logList        ui.ListState
	cachedLogs     []core.LogEntry
	cachedLogSeq   uint64

	selectedProxyGroup string
	proxySearch        string
	proxySortByDelay   bool
	proxyGridList      ui.ListState

	settingsTab              int
	settingsDraft            config.Settings
	settingsPortText         string
	settingsMixedPortText    string
	settingsDelayTimeoutText string
	settingsDirty            bool
	settingsErr              string
	ppTestMu                 sync.Mutex
	ppTestLoading            bool
	ppTestOK                 string
	ppTestErr                string
	subPPTestMu              sync.Mutex
	subPPTestLoading         bool
	subPPTestOK              string
	subPPTestErr             string
	binCheckMu               sync.Mutex
	binCheckLoading          bool
	binCheckOK               string
	binCheckErr              string
}

// NewAppView creates the root AppView bound to ctrl.
func NewAppView(ctrl *app.Controller) *AppView {
	_ = RegisterEmbeddedFonts()
	snap := ctrl.Snapshot()
	defaultTab := TabSubscriptions
	if len(snap.AppState.Subscriptions) > 0 {
		defaultTab = TabProxies
	}
	return &AppView{
		ctrl:                     ctrl,
		activeTab:                defaultTab,
		logsAutoScroll:           true,
		settingsDraft:            snap.AppState.Settings,
		settingsPortText:         fmt.Sprintf("%d", snap.AppState.Settings.SysProxyPort),
		settingsMixedPortText:    fmt.Sprintf("%d", snap.AppState.Settings.MixedListenPort),
		settingsDelayTimeoutText: fmt.Sprintf("%d", snap.AppState.Settings.DelayTestTimeoutMs),
	}
}

// View builds one native UI frame from Controller and AppView state.
func (v *AppView) View(c *ui.Context) {
	applyBATheme(c)
	st := v.ctrl.Snapshot()

	if !v.settingsDirty {
		v.settingsDraft = st.AppState.Settings
		v.settingsPortText = fmt.Sprintf("%d", st.AppState.Settings.SysProxyPort)
		v.settingsMixedPortText = fmt.Sprintf("%d", st.AppState.Settings.MixedListenPort)
		v.settingsDelayTimeoutText = fmt.Sprintf("%d", st.AppState.Settings.DelayTestTimeoutMs)
	}

	if st.Notice.ID != 0 && st.Notice.ID != v.lastNoticeID && st.Notice.Message != "" {
		v.lastNoticeID = st.Notice.ID
		c.AddToast(ui.Toast{
			ID:      fmt.Sprintf("notice-%d", st.Notice.ID),
			Title:   st.Notice.Message,
			Type:    st.Notice.Level,
			Timeout: 4 * time.Second,
		})
	}

	reduceMotion := st.AppState.Settings.ReduceMotion
	v.ctrl.SetLogsVisible(v.activeTab == TabLogs)
	if v.activeTab != TabLogs && v.cachedLogs != nil {
		v.cachedLogs = nil
		v.cachedLogSeq = 0
	}

	ui.Box(c).Fill().Children(func() {
		BreathingBackground(c, reduceMotion)

		ui.Column(c).Fill().Children(func() {
			v.renderTopbar(c, st, reduceMotion)

			ui.Box(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				switch v.activeTab {
				case TabProxies:
					v.renderProxies(c, st, reduceMotion)
				case TabSubscriptions:
					v.renderSubscriptions(c, st, reduceMotion)
				case TabLogs:
					v.renderLogs(c, st, reduceMotion)
				case TabSettings:
					v.renderSettings(c, st, reduceMotion)
				}
			})

			BottomNav(c, &v.activeTab, len(st.AppState.Subscriptions))
		})

		v.renderSubModal(c, reduceMotion)
		v.renderDeleteModal(c, reduceMotion)
		v.renderCoreReleasesModal(c, st, reduceMotion)
		v.renderCoreImportModal(c, reduceMotion)
		v.renderCoreDeleteModal(c, reduceMotion)
		v.renderToasts(c)
	})
}

func (v *AppView) renderTopbar(c *ui.Context, st app.UIState, reduceMotion bool) {
	a := loadAssets()
	running := st.Core.Status == core.StatusRunning ||
		st.Core.Status == core.StatusStarting ||
		st.Core.Status == core.StatusReloading

	topbar := ui.Box(c).FillWidth().Height(72).
		Background(ColorWhite).
		BorderWidth(0, 0, 2, 0).
		BorderColor(ColorLine)
	if !IsSoftwareRenderMode() {
		topbar.Shadow(0, 3, 8, 0, ui.RGBA(0x2D, 0x4C, 0x72, 0.08))
	}
	topbar.Children(func() {
		// Left-fading Common_Top_Menu_Bg sprite.
		ui.Image(c, a.TopMenuBg).
			Absolute().Left(0).Top(0).Bottom(0).Width(280).
			PassThrough().Fit(ui.Cover).ObjectPosition(0, 0).Opacity(0.72)

		ui.Row(c).Fill().Padding(0, 24).AlignItems(ui.Center).Gap(12).Children(func() {
			// Unique BoxArchive BA brand title logo (never duplicated elsewhere).
			w, h := ui.ImageSize(a.BrandLogo)
			ratio := float32(2.45)
			if w > 0 && h > 0 {
				ratio = w / h
			}
			ui.Image(c, a.BrandLogo).
				Height(40).
				AspectRatio(ratio).
				Fit(ui.Contain).
				Label("BoxArchive")

			ui.Spacer(c)

			// Status chip.
			dotCol, statusLabel, txtCol := coreStatusStyle(st.Core.Status)
			StatusPill(c, statusLabel, dotCol, ColorPaleBlue, txtCol)

			if st.SysProxyEnabled && st.SysProxyEndpoint.Address() != "" {
				StatusPill(c, "系统代理 "+st.SysProxyEndpoint.Address(), ColorCyan, ColorWhite, ColorNavy)
			}

			if running {
				if BAButton(c, ButtonOpts{
					Key:          "topbar-reload",
					Label:        "重载",
					Variant:      BtnSecondary,
					Shape:        ShapeSloped10,
					Compact:      true,
					Disabled:     st.AppState.ActiveSubID == "",
					ReduceMotion: reduceMotion,
				}).Clicked() {
					go func() { _ = v.ctrl.ReloadCore() }()
				}
				if BAButton(c, ButtonOpts{
					Key:          "topbar-stop",
					Label:        "停止内核",
					Variant:      BtnConfirm,
					Shape:        ShapeSloped10,
					Compact:      true,
					ReduceMotion: reduceMotion,
				}).Clicked() {
					go func() { _ = v.ctrl.StopCore() }()
				}
			} else {
				if BAButton(c, ButtonOpts{
					Key:          "topbar-start",
					Label:        "启动内核",
					Variant:      BtnPrimary,
					Shape:        ShapeSloped10,
					Compact:      true,
					Disabled:     st.AppState.ActiveSubID == "",
					ReduceMotion: reduceMotion,
				}).Clicked() {
					go func() { _ = v.ctrl.StartCore() }()
				}
			}
		})
	})
}

func coreStatusStyle(status core.Status) (dot ui.Color, label string, text ui.Color) {
	switch status {
	case core.StatusRunning:
		return ColorOK, "内核运行中", ColorOK
	case core.StatusStarting, core.StatusReloading:
		return ColorWarn, "启动/重载中", ColorWarn
	case core.StatusError:
		return ColorError, "内核异常", ColorError
	default:
		return ColorMutedText, "内核已停止", ColorSecondaryText
	}
}

func (v *AppView) renderToasts(c *ui.Context) {
	ui.ToastViewportBase(c, func(viewport ui.Element, toasts []ui.Toast) {
		viewport.Padding(16, 20, 78, 20).AlignItems(ui.Center).Gap(8)
		for _, t := range toasts {
			toast := ui.ToastBase(c, t)
			accent := ColorCyan
			switch t.Type {
			case "error":
				accent = ColorError
			case "warn":
				accent = ColorYellow
			case "ok":
				accent = ColorCyan
			}
			toast.Root.Row().Gap(10).Padding(10, 16).Radius(4).
				Background(ColorDeepBlue).
				BorderWidth(0, 0, 0, 5).BorderColor(accent).
				Shadow(0, 4, 16, 0, ui.RGBA(0x17, 0x2B, 0x40, 0.25)).
				MaxWidth(560).
				AlignItems(ui.Center)
			toast.Root.Children(func() {
				ui.Text(c, t.Title).Grow(1).FontSize(12.5).TextColor(ColorWhite)
				closeBtn := toast.CloseButton().Size(28, 28).Center().Cursor(ui.CursorPointer).Label("关闭提示")
				closeBtn.Children(func() {
					ui.Text(c, "×").FontSize(15).Bold().TextColor(ColorPaleBlue)
				})
			})
		}
	})
}
