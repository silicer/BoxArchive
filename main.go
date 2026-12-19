// BoxArchive is a lightweight pure-Go sing-box desktop client built with
// github.com/egoist/mygo and styled after ba-frontend-style.
package main

import (
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"boxarchive/internal/app"
	"boxarchive/internal/config"
	"boxarchive/internal/core"
	"boxarchive/internal/sysproxy"
	uiview "boxarchive/internal/ui"
)

var appVersion = "0.1.0"

func initMemoryTuning() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(32 << 20)
	}
}

func applyRendererMode(disableGPU, userSetGPUEnv bool) {
	if userSetGPUEnv {
		return
	}
	if disableGPU {
		_ = os.Setenv("MYGO_GPU", "0")
	} else {
		_ = os.Unsetenv("MYGO_GPU")
	}
}

func main() {
	initMemoryTuning()

	mygo.App.SetName("BoxArchive")
	mygo.App.SetVersion(appVersion)

	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	_, userSetGPUEnv := os.LookupEnv("MYGO_GPU")

	paths, err := config.ResolvePaths()
	if err != nil {
		log.Fatalf("resolve portable data directory: %v", err)
	}
	store, err := config.OpenStore(paths)
	if err != nil {
		log.Fatalf("open config store: %v", err)
	}

	applyRendererMode(store.Snapshot().Settings.DisableGPU, userSetGPUEnv)

	coreMgr := core.NewManager()
	if err := uiview.RegisterEmbeddedFonts(); err != nil {
		coreMgr.AppendAppLog("warn", fmt.Sprintf("注册内置 Emoji 字体失败（将回退系统字体）: %v", err))
	}
	sp := sysproxy.NewController()
	ctrl := app.NewController(store, coreMgr, sp)
	ctrl.SetSettingsSavedHook(func(st config.Settings) {
		applyRendererMode(st.DisableGPU, userSetGPUEnv)
	})

	mygo.App.OnSecondInstance(func(_ []string, _ string) {
		ctrl.ShowMainWindow()
	})
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnQuitCanceled(func() {
		ctrl.SetQuitting(false)
	})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		ctrl.Shutdown()
	})

	var trayMgr *app.TrayManager
	mygo.App.WhenReady(func() {
		openedAtLogin := mygo.App.WasOpenedAtLogin()
		appView := uiview.NewAppView(ctrl)

		ctrl.SetWindowFactory(func() *mygo.Window {
			win := mygo.NewWindow(mygo.WindowOptions{
				Title:     "BoxArchive",
				Width:     920,
				Height:    660,
				MinWidth:  680,
				MinHeight: 520,
				Content:   ui.View(appView.View),
			})
			ctrl.AttachWindow(win)

			win.OnClosed(func() {
				ctrl.DetachWindow(win)
				uiview.ReleaseAssets()
				if trayMgr != nil {
					trayMgr.ScheduleRefresh()
				}
				if !ctrl.IsQuitting() {
					time.AfterFunc(300*time.Millisecond, func() {
						if !ctrl.HasOpenWindow() && !ctrl.IsQuitting() {
							app.TrimMemory()
						}
					})
				}
			})
			return win
		})

		var trayErr error
		trayMgr, trayErr = app.InitTray(ctrl)
		if trayErr != nil {
			coreMgr.AppendAppLog("warn", fmt.Sprintf("系统托盘初始化失败: %v", trayErr))
		}

		// Open the main window lazily unless launched silently at login with a working tray.
		if !openedAtLogin || trayErr != nil {
			ctrl.ShowMainWindow()
		}

		mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
			if trayMgr != nil {
				trayMgr.Destroy()
			}
		})

		ctrl.HandleStartup(openedAtLogin)
	})

	if err := mygo.App.Run(); err != nil {
		ctrl.Shutdown()
		log.Fatal(err)
	}
	ctrl.Shutdown()
}
