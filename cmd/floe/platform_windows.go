//go:build windows

package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"floe/internal/app"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

//go:embed assets/floe.ico
var trayIcon []byte

const (
	floeTrayWindowClass = "FloeTrayWindow"

	wmClose         = 0x0010
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmAppTray       = 0x8001
	wmShowDesktop   = 0x8002

	csDblClks = 0x0008

	imageIcon      = 1
	lrLoadFromFile = 0x0010
	lrDefaultSize  = 0x0040

	nimAdd        = 0x00000000
	nimDelete     = 0x00000002
	nimSetVersion = 0x00000004
	nifMessage    = 0x00000001
	nifIcon       = 0x00000002
	nifTip        = 0x00000004
	nifShowTip    = 0x00000080
	notifyVersion = 4

	mfString    = 0x00000000
	mfGray      = 0x00000001
	mfChecked   = 0x00000008
	mfPopup     = 0x00000010
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	menuOpen             = 1001
	menuPowerShell       = 1002
	menuAbout            = 1003
	menuQuit             = 1004
	menuOpenAtStart      = 1005
	menuDesktop          = 1006
	menuDeskMeldSettings = 1007
	menuDeskMeldNewTab   = 1008
	menuDeskMeldRight    = 1009
	menuDeskMeldDown     = 1010
	menuTargetWindows    = 1011
	menuTargetDeskMeld   = 1012
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	shell32                 = windows.NewLazySystemDLL("shell32.dll")
	kernel32                = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterClassEx     = user32.NewProc("RegisterClassExW")
	procCreateWindowEx      = user32.NewProc("CreateWindowExW")
	procDefWindowProc       = user32.NewProc("DefWindowProcW")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procPostMessage         = user32.NewProc("PostMessageW")
	procLoadImage           = user32.NewProc("LoadImageW")
	procDestroyIcon         = user32.NewProc("DestroyIcon")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenu          = user32.NewProc("AppendMenuW")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	procGetDoubleClickTime  = user32.NewProc("GetDoubleClickTime")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procFindWindow          = user32.NewProc("FindWindowW")
	procIsIconic            = user32.NewProc("IsIconic")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procShellNotifyIcon     = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandle     = kernel32.NewProc("GetModuleHandleW")
	activeTray              *nativeTray
)

type point struct {
	X int32
	Y int32
}

type windowClassEx struct {
	Size        uint32
	Style       uint32
	WindowProc  uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    uintptr
	Icon        uintptr
	Cursor      uintptr
	Background  uintptr
	MenuName    *uint16
	ClassName   *uint16
	SmallIcon   uintptr
}

type notifyIconData struct {
	Size        uint32
	Window      uintptr
	ID          uint32
	Flags       uint32
	Callback    uint32
	Icon        uintptr
	Tip         [128]uint16
	State       uint32
	StateMask   uint32
	Info        [256]uint16
	Version     uint32
	InfoTitle   [64]uint16
	InfoFlags   uint32
	GUID        windows.GUID
	BalloonIcon uintptr
}

type nativeTray struct {
	window           uintptr
	icon             uintptr
	server           *app.Server
	preferences      *app.Preferences
	desktop          *desktopWindow
	about            *mygo.Window
	deskMeldSettings *mygo.Window
	nid              notifyIconData
}

func acquireSingleInstance() (func(), bool, error) {
	return acquireOrActivate(trySingleInstance, findWindowByClass, findWindowByTitle, 5*time.Second)
}

func trySingleInstance() (func(), bool, error) {
	name, err := windows.UTF16PtrFromString(`Local\Floe-Core-9B8D42D1-58E5-4C09-ACD2-D973C220E78C`)
	if err != nil {
		return nil, false, err
	}
	handle, err := windows.CreateMutex(nil, true, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return func() {}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return func() { _ = windows.CloseHandle(handle) }, true, nil
}

// A tray may already be gone while the first process is shutting down.
// Recheck the mutex instead of silently discarding a launch in that interval.
func acquireOrActivate(try func() (func(), bool, error), findTray, findDesktop func(string) uintptr, timeout time.Duration) (func(), bool, error) {
	deadline := time.Now().Add(timeout)
	var notified uintptr
	for {
		release, first, err := try()
		if err != nil || first {
			return release, first, err
		}
		if window := findDesktop(desktopWindowTitle); window != 0 {
			// The second launch is allowed to bring the first instance forward.
			activateWindow(window)
			return release, false, nil
		}
		if tray := findTray(floeTrayWindowClass); tray != 0 && tray != notified {
			if ok, _, _ := procPostMessage.Call(tray, wmShowDesktop, 0, 0); ok != 0 {
				notified = tray
			}
		}
		if time.Now().After(deadline) {
			return nil, false, errors.New("已有 Floe 进程正在启动或退出，但未能打开工作区。请稍后重试，或从系统托盘退出 Floe 后重新打开。")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func findWindowByClass(className string) uintptr {
	class, err := windows.UTF16PtrFromString(className)
	if err != nil {
		return 0
	}
	window, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(class)), 0)
	return window
}

func findWindowByTitle(title string) uintptr {
	text, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return 0
	}
	window, _, _ := procFindWindow.Call(0, uintptr(unsafe.Pointer(text)))
	return window
}

func activateWindow(window uintptr) {
	iconic, _, _ := procIsIconic.Call(window)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(window, windows.SW_RESTORE)
	} else {
		_, _, _ = procShowWindow.Call(window, windows.SW_SHOW)
	}
	_, _, _ = procSetForegroundWindow.Call(window)
}

func platformFatal(message string) {
	messageBox(message, windows.MB_OK|windows.MB_ICONERROR)
}

func messageBox(value string, style uint32) {
	text, _ := windows.UTF16PtrFromString(value)
	title, _ := windows.UTF16PtrFromString("Floe")
	_, _ = windows.MessageBox(0, text, title, style)
}

func runPlatform(server *app.Server, initialURL, dataDir string, done <-chan error, noOpen, openGUI bool, preferences *app.Preferences) {
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	mygo.App.SetName("Floe")
	mygo.App.OnWindowAllClosed(func() {})
	loopDone := make(chan struct{})
	defer close(loopDone)
	var tray *nativeTray
	mygo.App.WhenReady(func() {
		var err error
		tray, err = newNativeTray(server, preferences)
		if err != nil {
			fail("Floe 托盘初始化失败", err)
			mygo.App.Quit()
			return
		}
		tray.desktop = newDesktopWindow(initialURL, dataDir, preferences)
		if openGUI {
			tray.desktop.open()
		}
		if !noOpen && preferences.OpenBrowserOnStartup() {
			go tray.openUI()
		}
		window := tray.window
		go func() {
			select {
			case err := <-done:
				app.LogServeError(err)
				_, _, _ = procPostMessage.Call(window, wmClose, 0, 0)
			case <-loopDone:
			}
		}()
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { tray.close() })
	if err := mygo.App.Run(); err != nil {
		tray.close()
		fail("Floe 桌面事件循环启动失败", err)
	}
}

func newNativeTray(server *app.Server, preferences *app.Preferences) (*nativeTray, error) {
	iconPath, err := writeTrayIcon()
	if err != nil {
		return nil, err
	}
	iconName, _ := windows.UTF16PtrFromString(iconPath)
	icon, _, loadErr := procLoadImage.Call(0, uintptr(unsafe.Pointer(iconName)), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize)
	if icon == 0 {
		return nil, fmt.Errorf("load tray icon: %w", loadErr)
	}

	instance, _, instanceErr := procGetModuleHandle.Call(0)
	if instance == 0 {
		return nil, fmt.Errorf("get module handle: %w", instanceErr)
	}
	className, _ := windows.UTF16PtrFromString(floeTrayWindowClass)
	wc := windowClassEx{
		Size: uint32(unsafe.Sizeof(windowClassEx{})), Style: csDblClks,
		WindowProc: windows.NewCallback(trayWindowProc), Instance: instance,
		Icon: icon, ClassName: className, SmallIcon: icon,
	}
	registered, _, registerErr := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	if registered == 0 {
		_, _, _ = procDestroyIcon.Call(icon)
		return nil, fmt.Errorf("register tray window: %w", registerErr)
	}
	windowName, _ := windows.UTF16PtrFromString("Floe")
	window, _, createErr := procCreateWindowEx.Call(
		0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(windowName)), 0,
		0, 0, 0, 0, 0, 0, instance, 0,
	)
	if window == 0 {
		_, _, _ = procDestroyIcon.Call(icon)
		return nil, fmt.Errorf("create tray window: %w", createErr)
	}
	tray := &nativeTray{window: window, icon: icon, server: server, preferences: preferences}
	tray.nid = notifyIconData{
		Size: uint32(unsafe.Sizeof(notifyIconData{})), Window: window, ID: 1,
		Flags: nifMessage | nifIcon | nifTip | nifShowTip, Callback: wmAppTray, Icon: icon,
	}
	copyUTF16(tray.nid.Tip[:], "Floe · Remote file workspace")
	activeTray = tray
	added, _, addErr := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&tray.nid)))
	if added == 0 {
		tray.close()
		return nil, fmt.Errorf("add tray icon: %w", addErr)
	}
	tray.nid.Version = notifyVersion
	_, _, _ = procShellNotifyIcon.Call(nimSetVersion, uintptr(unsafe.Pointer(&tray.nid)))
	return tray, nil
}

func writeTrayIcon() (string, error) {
	dir := filepath.Join(os.TempDir(), "Floe")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	iconPath := filepath.Join(dir, "floe.ico")
	if err := os.WriteFile(iconPath, trayIcon, 0o600); err != nil {
		return "", err
	}
	return iconPath, nil
}

func (t *nativeTray) close() {
	if t == nil {
		return
	}
	if t.nid.Window != 0 {
		_, _, _ = procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&t.nid)))
		t.nid.Window = 0
	}
	if t.icon != 0 {
		_, _, _ = procDestroyIcon.Call(t.icon)
		t.icon = 0
	}
	if t.window != 0 {
		_, _, _ = procDestroyWindow.Call(t.window)
		t.window = 0
	}
	activeTray = nil
}

func trayWindowProc(window uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmAppTray:
		event := uint32(lParam & 0xffff)
		if event == wmLButtonDblClk && activeTray != nil && activeTray.desktop != nil {
			activeTray.desktop.open()
		} else if event == wmRButtonUp && activeTray != nil {
			activeTray.showMenu()
		}
		return 0
	case wmShowDesktop:
		if activeTray != nil && activeTray.desktop != nil {
			activeTray.desktop.open()
		}
		return 0
	case wmClose:
		mygo.App.Quit()
		return 0
	}
	result, _, _ := procDefWindowProc.Call(window, uintptr(message), wParam, lParam)
	return result
}

func (t *nativeTray) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	appendMenu(menu, mfString|mfGray, 0, "Floe Core 已连接")
	appendMenu(menu, mfSeparator, 0, "")
	appendMenu(menu, mfString, menuOpen, "在浏览器中打开")
	appendMenu(menu, mfString, menuDesktop, "打开桌面窗口")
	appendMenu(menu, mfString, menuPowerShell, "打开 PowerShell（Windows Terminal）")
	deskMeldMenu, _, _ := procCreatePopupMenu.Call()
	if deskMeldMenu != 0 {
		appendMenu(deskMeldMenu, mfString, menuDeskMeldNewTab, "新标签页")
		appendMenu(deskMeldMenu, mfString, menuDeskMeldRight, "当前窗格右侧")
		appendMenu(deskMeldMenu, mfString, menuDeskMeldDown, "当前窗格下方")
		appendMenu(menu, mfPopup, deskMeldMenu, "在 DeskMeld 中打开 PowerShell")
	}
	appendMenu(menu, mfString, menuDeskMeldSettings, "DeskMeld 设置…")
	appendMenu(menu, mfSeparator, 0, "")
	windowsTargetFlags, deskMeldTargetFlags := uint32(mfString), uint32(mfString)
	if t.preferences.TerminalTarget() == "deskmeld" {
		deskMeldTargetFlags |= mfChecked
	} else {
		windowsTargetFlags |= mfChecked
	}
	appendMenu(menu, windowsTargetFlags, menuTargetWindows, "SSH 默认终端：Windows Terminal")
	appendMenu(menu, deskMeldTargetFlags, menuTargetDeskMeld, "SSH 默认终端：DeskMeld")
	startupFlags := uint32(mfString)
	if t.preferences.OpenBrowserOnStartup() {
		startupFlags |= mfChecked
	}
	appendMenu(menu, startupFlags, menuOpenAtStart, "启动时自动打开浏览器")
	appendMenu(menu, mfSeparator, 0, "")
	appendMenu(menu, mfString, menuAbout, "关于 Floe")
	appendMenu(menu, mfSeparator, 0, "")
	appendMenu(menu, mfString, menuQuit, "退出 Floe")

	var cursor point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	_, _, _ = procSetForegroundWindow.Call(t.window)
	command, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd, uintptr(cursor.X), uintptr(cursor.Y), 0, t.window, 0)
	switch command {
	case menuOpen:
		go t.openUI()
	case menuDesktop:
		t.desktop.open()
	case menuPowerShell:
		go func() {
			if err := app.LaunchPowerShell(""); err != nil {
				log.Printf("open PowerShell: %v", err)
				platformFatal("无法打开 Windows Terminal。\n\n" + err.Error())
			}
		}()
	case menuDeskMeldNewTab, menuDeskMeldRight, menuDeskMeldDown:
		placement := "new-tab"
		if command == menuDeskMeldRight {
			placement = "split-right"
		} else if command == menuDeskMeldDown {
			placement = "split-down"
		}
		go func() {
			if err := t.preferences.LaunchDeskMeldPowerShell(placement); err != nil {
				log.Printf("open DeskMeld PowerShell: %v", err)
				platformFatal("无法在 DeskMeld 中打开 PowerShell。\n\n" + err.Error())
			}
		}()
	case menuDeskMeldSettings:
		t.showDeskMeldSettings()
	case menuTargetWindows, menuTargetDeskMeld:
		target := "windows-terminal"
		if command == menuTargetDeskMeld {
			target = "deskmeld"
			if err := app.ValidateDeskMeldPath(t.preferences.DeskMeldPath()); err != nil {
				platformFatal(err.Error())
				break
			}
		}
		if err := t.preferences.SetTerminalTarget(target); err != nil {
			log.Printf("save terminal target: %v", err)
			platformFatal("无法保存默认终端设置。\n\n" + err.Error())
		}
	case menuOpenAtStart:
		next := !t.preferences.OpenBrowserOnStartup()
		if err := t.preferences.SetOpenBrowserOnStartup(next); err != nil {
			log.Printf("save preferences: %v", err)
			platformFatal("无法保存启动设置。\n\n" + err.Error())
		}
	case menuAbout:
		t.showAbout()
	case menuQuit:
		_, _, _ = procPostMessage.Call(t.window, wmClose, 0, 0)
	}
}

func (t *nativeTray) openUI() {
	if err := app.OpenBrowser(t.server.LaunchURL()); err != nil {
		log.Printf("open browser: %v", err)
		platformFatal("无法打开默认浏览器。\n\n" + err.Error())
	}
}

func appendMenu(menu uintptr, flags uint32, id uintptr, label string) {
	var text *uint16
	if label != "" {
		text, _ = windows.UTF16PtrFromString(label)
	}
	_, _, _ = procAppendMenu.Call(menu, uintptr(flags), id, uintptr(unsafe.Pointer(text)))
}

func copyUTF16(target []uint16, value string) {
	encoded, _ := windows.UTF16FromString(value)
	copy(target, encoded)
}
