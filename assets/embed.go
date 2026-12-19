// Package assets embeds BoxArchive's visual textures, brand title logo,
// BA-style navigation icons, and system tray icons.
package assets

import _ "embed"

var (
	// BrandLogoPNG is the unique BA-style BoxArchive title logo.
	//go:embed brand-logo.png
	BrandLogoPNG []byte

	// TrayIdlePNG is the 64x64 system tray icon when sing-box is stopped.
	//go:embed tray-idle.png
	TrayIdlePNG []byte

	// TrayActivePNG is the 64x64 system tray icon when sing-box is running.
	//go:embed tray-active.png
	TrayActivePNG []byte

	// ScenarioBgPNG is the base geometric grid background.
	//go:embed background/Scenario_Bg.png
	ScenarioBgPNG []byte

	// BGPoliLight1PNG is the first breathing geometric light layer.
	//go:embed background/UITex_BGPoliLight_1.png
	BGPoliLight1PNG []byte

	// BGPoliLight4PNG is the second anti-phase breathing geometric light layer.
	//go:embed background/UITex_BGPoliLight_4.png
	BGPoliLight4PNG []byte

	// AngleBtnDecoPNG is the fading diagonal triangle decoration for hero cards.
	//go:embed background/Image_AngleBtn_Deco.png
	AngleBtnDecoPNG []byte

	// PopupDeco1PNG is the bottom-right popup background decoration.
	//go:embed background/Popup_Img_Deco_1.png
	PopupDeco1PNG []byte

	// PopupDeco2PNG is the top-left popup header decoration.
	//go:embed background/Popup_Img_Deco_2.png
	PopupDeco2PNG []byte

	// TopMenuBgPNG is the left-fading topbar triangle decoration.
	//go:embed background/Common_Top_Menu_Bg.png
	TopMenuBgPNG []byte

	// NavProxiesSVG is the original BA-style icon for Proxies.
	//go:embed icons/nav-proxies.svg
	NavProxiesSVG []byte

	// NavSubscriptionsSVG is the original BA-style icon for Subscriptions.
	//go:embed icons/nav-subscriptions.svg
	NavSubscriptionsSVG []byte

	// NavLogsSVG is the original BA-style icon for Logs.
	//go:embed icons/nav-logs.svg
	NavLogsSVG []byte

	// NavSettingsSVG is the original BA-style icon for Settings.
	//go:embed icons/nav-settings.svg
	NavSettingsSVG []byte

	// DecoShapesSVG is the subtle △ × ＋ ○ meta decoration.
	//go:embed icons/deco-shapes.svg
	DecoShapesSVG []byte
)
