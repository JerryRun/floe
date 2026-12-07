package main

import (
	"strings"

	"floe/internal/app"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const deskMeldGitHubURL = "https://github.com/JerryRun/deskmeld"

func (t *nativeTray) showDeskMeldSettings() {
	if t.deskMeldSettings != nil {
		if t.deskMeldSettings.IsMinimized() {
			t.deskMeldSettings.Restore()
		}
		t.deskMeldSettings.Show()
		t.deskMeldSettings.Focus()
		return
	}
	path := t.preferences.DeskMeldPath()
	var message string
	var browsing bool
	window := mygo.NewWindow(mygo.WindowOptions{
		Title: "DeskMeld 设置", Width: 590, Height: 250, MinWidth: 475, MinHeight: 235,
		Content: ui.View(func(c *ui.Context) {
			c.SetTheme(desktopTheme)
			ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Grow(1).Padding(18, 20).Gap(8).Children(func() {
					ui.Text(c, "DeskMeld.exe 路径").FontSize(15).Bold()
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						if ui.TextInput(c, &path).Label("DeskMeld.exe 路径").AutoFocus().Grow(1).MinWidth(0).
							Height(30).Placeholder(`C:\Tools\DeskMeld\DeskMeld.exe`).Changed() {
							message = ""
						}
						if desktopDialogButton(c, "浏览…", false, browsing).Height(30).Clicked() {
							browsing = true
							parent := t.deskMeldSettings
							go func() {
								files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
									Parent: parent, Title: "选择 DeskMeld.exe",
									Filters: []mygo.FileFilter{{Name: "可执行文件", Extensions: []string{"exe"}}},
								})
								parent.Update(func() {
									browsing = false
									if err != nil {
										message = err.Error()
									} else if len(files) > 0 {
										path, message = files[0], ""
									}
								})
							}()
						}
					})
					ui.Text(c, "请选择解压后支持 Floe 接入的 DeskMeld.exe。留空可清除路径。").
						FontSize(12).TextColor(c.Theme().TextMuted)
					ui.Link(c, "GitHub · JerryRun/deskmeld", deskMeldGitHubURL)
					if message != "" {
						ui.Text(c, message).FontSize(12).TextColor(ui.Hex("#9b2222"))
					}
				})
				ui.Row(c).Padding(10, 20).Gap(8).AlignItems(ui.Center).Justify(ui.End).
					Background(c.Theme().Surface).BorderWidth(1, 0, 0, 0).BorderColor(c.Theme().Border).Children(func() {
					if desktopDialogButton(c, "取消", false, browsing).Clicked() || (!browsing && c.Shortcut(0, ui.KeyEscape)) {
						t.deskMeldSettings.Close()
					}
					if desktopDialogButton(c, "保存", true, browsing).Clicked() {
						candidate := strings.TrimSpace(path)
						if candidate != "" {
							if err := app.ValidateDeskMeldPath(candidate); err != nil {
								message = err.Error()
								return
							}
						}
						if err := t.preferences.SetDeskMeldPath(candidate); err != nil {
							message = "无法保存路径。 " + err.Error()
							return
						}
						t.deskMeldSettings.Close()
					}
				})
			})
		}),
	})
	t.deskMeldSettings = window
	_ = window.SetIcon(desktopBrandPNG)
	window.OnClosed(func() { t.deskMeldSettings = nil })
	window.Focus()
}
