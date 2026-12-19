package app

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/egoist/mygo"

	"boxarchive/assets"
	"boxarchive/internal/core"
)

// TrayManager owns the system tray icon and dynamic context menu.
type TrayManager struct {
	ctrl       *Controller
	tray       *mygo.Tray
	mu         sync.Mutex
	activeIcon bool
	hasIconSet bool
}

// InitTray creates the system tray icon and wires platform-appropriate click
// and menu behavior.
func InitTray(ctrl *Controller) (*TrayManager, error) {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "boxarchive-tray",
		Icon:           assets.TrayIdlePNG,
		IconIsTemplate: false,
		ToolTip:        "BoxArchive — 已停止",
	})
	if err != nil {
		return nil, err
	}

	tm := &TrayManager{
		ctrl: ctrl,
		tray: tray,
	}

	if runtime.GOOS == "linux" {
		// AppIndicator relies on a tray menu, while DEs supporting activate also call OnClick.
		tray.SetMenu(tm.buildMenu())
		tray.OnClick(ctrl.ToggleMainWindow)
	} else {
		// Leave Menu unset on macOS/Windows so primary click toggles the main window
		// and right-click pops up the live menu.
		tray.OnClick(ctrl.ToggleMainWindow)
		tray.OnRightClick(func() {
			tray.SetMenu(tm.buildMenu())
			defer tray.SetMenu(nil)
			tray.PopUpMenu()
		})
	}

	ctrl.AttachTray(tm)
	tm.Refresh()
	return tm, nil
}

// Destroy removes the system tray icon on app quit.
func (tm *TrayManager) Destroy() {
	if tm != nil && tm.tray != nil {
		tm.tray.Destroy()
	}
}

// ScheduleRefresh schedules a tray icon, tooltip, and menu update on the main thread.
func (tm *TrayManager) ScheduleRefresh() {
	if tm == nil || tm.tray == nil {
		return
	}
	mygo.RunOnMain(tm.Refresh)
}

// Refresh updates the tray icon, tooltip, and (on Linux) attached menu.
func (tm *TrayManager) Refresh() {
	if tm == nil || tm.tray == nil {
		return
	}
	st := tm.ctrl.Snapshot()
	running := st.Core.Status == core.StatusRunning || st.Core.Status == core.StatusStarting || st.Core.Status == core.StatusReloading

	tm.mu.Lock()
	iconChanged := !tm.hasIconSet || tm.activeIcon != running
	tm.activeIcon = running
	tm.hasIconSet = true
	tm.mu.Unlock()

	if iconChanged {
		icon := assets.TrayIdlePNG
		if running {
			icon = assets.TrayActivePNG
		}
		_ = tm.tray.SetIcon(icon, false)
	}

	activeName := "未选择订阅"
	for _, s := range st.AppState.Subscriptions {
		if s.ID == st.AppState.ActiveSubID {
			activeName = s.Name
			break
		}
	}

	var tip string
	switch st.Core.Status {
	case core.StatusRunning:
		tip = fmt.Sprintf("BoxArchive — 运行中 (%s)", activeName)
	case core.StatusStarting, core.StatusReloading:
		tip = fmt.Sprintf("BoxArchive — 启动/重载中 (%s)", activeName)
	case core.StatusError:
		tip = "BoxArchive — 内核异常"
	default:
		tip = "BoxArchive — 已停止"
	}
	if st.SysProxyEnabled && st.SysProxyEndpoint.Address() != "" {
		tip += " · 系统代理 " + st.SysProxyEndpoint.Address()
	}
	tm.tray.SetToolTip(tip)

	if runtime.GOOS == "linux" {
		tm.tray.SetMenu(tm.buildMenu())
	}
}

func (tm *TrayManager) buildMenu() *mygo.Menu {
	st := tm.ctrl.Snapshot()
	running := st.Core.Status == core.StatusRunning || st.Core.Status == core.StatusStarting || st.Core.Status == core.StatusReloading

	activeName := "未选择"
	for _, s := range st.AppState.Subscriptions {
		if s.ID == st.AppState.ActiveSubID {
			activeName = s.Name
			break
		}
	}

	statusLabel := fmt.Sprintf("○ 已停止 · %s", activeName)
	switch st.Core.Status {
	case core.StatusRunning:
		statusLabel = fmt.Sprintf("● 运行中 · %s", activeName)
	case core.StatusStarting, core.StatusReloading:
		statusLabel = fmt.Sprintf("◐ 处理中 · %s", activeName)
	case core.StatusError:
		statusLabel = fmt.Sprintf("▲ 异常 · %s", activeName)
	}

	toggleLabel := "启动 sing-box"
	if running {
		toggleLabel = "停止 sing-box"
	}

	var subItems []*mygo.MenuItem
	if len(st.AppState.Subscriptions) == 0 {
		subItems = []*mygo.MenuItem{
			{Label: "（暂无订阅）", Disabled: true},
		}
	} else {
		for _, sub := range st.AppState.Subscriptions {
			subID := sub.ID
			label := sub.Name
			if !sub.HasConfig {
				label += " (未拉取)"
			}
			subItems = append(subItems, &mygo.MenuItem{
				Label:   label,
				Type:    mygo.MenuItemRadio,
				Checked: sub.ID == st.AppState.ActiveSubID,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					go func() { _ = tm.ctrl.SwitchSubscription(subID) }()
				},
			})
		}
	}

	proxyLabel := "系统代理"
	if st.SysProxyEnabled && st.SysProxyEndpoint.Address() != "" {
		proxyLabel = fmt.Sprintf("系统代理 (%s)", st.SysProxyEndpoint.Address())
	} else if st.SysProxyPreview != "" {
		proxyLabel = fmt.Sprintf("系统代理 (%s)", st.SysProxyPreview)
	}

	winLabel := "打开主窗口"
	if tm.ctrl.HasOpenWindow() {
		winLabel = "隐藏主窗口"
	}

	items := []*mygo.MenuItem{
		{Label: statusLabel, Disabled: true},
		{
			Label: toggleLabel,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() {
					if running {
						_ = tm.ctrl.StopCore()
					} else {
						_ = tm.ctrl.StartCore()
					}
				}()
			},
		},
		{
			Label:    "重载配置",
			Disabled: !running || st.AppState.ActiveSubID == "",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() { _ = tm.ctrl.ReloadCore() }()
			},
		},
		mygo.Separator(),
		{
			Label:   "切换订阅",
			Submenu: subItems,
		},
		{
			Label:    "立即更新当前订阅",
			Disabled: st.AppState.ActiveSubID == "",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				id := st.AppState.ActiveSubID
				if id != "" {
					go tm.ctrl.UpdateSubscription(id)
				}
			},
		},
		{
			Label:    "更新全部订阅",
			Disabled: len(st.AppState.Subscriptions) == 0,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go tm.ctrl.UpdateAll()
			},
		},
		mygo.Separator(),
		{
			ID:      "sysproxy",
			Label:   proxyLabel,
			Type:    mygo.MenuItemCheckbox,
			Checked: st.SysProxyEnabled,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				go func() { _ = tm.ctrl.ToggleSystemProxy() }()
			},
		},
		{
			ID:      "autostart",
			Label:   "开机自动启动",
			Type:    mygo.MenuItemCheckbox,
			Checked: st.OpenAtLogin,
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				target := it.IsChecked()
				go func() { _ = tm.ctrl.SetOpenAtLogin(target) }()
			},
		},
		mygo.Separator(),
		{
			Label: winLabel,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				tm.ctrl.ToggleMainWindow()
			},
		},
		{
			Label: "退出 BoxArchive",
			Role:  mygo.RoleQuit,
		},
	}

	return mygo.NewMenu(items)
}
