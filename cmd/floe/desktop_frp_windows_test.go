package main

import (
	"testing"

	"floe/internal/core"
	"floe/internal/tunnel"

	"github.com/egoist/mygo/ui"
)

func TestSessionSidebarHover(t *testing.T) {
	w := &desktopWorkspace{providers: []core.ProviderInfo{{ID: "active", Name: "Active", Kind: "local"}, {ID: "idle", Name: "Idle", Kind: "sftp"}}}
	w.tabs[0] = []*desktopPanel{newDesktopPanel(desktopLocation{provider: "active"})}
	view := ui.NewTester(func(c *ui.Context) { c.SetTheme(desktopTheme); w.sessionSidebar(c) }, 320, 420)
	idle, ok := view.Find("Idle")
	if !ok {
		t.Fatal(view.Texts())
	}
	active, _ := view.Find("Active")
	pixel := func(r ui.Rect) uint32 {
		a, b, c, _ := view.Image().At(6, int(r.Y+r.H/2)).RGBA()
		return (a>>8)<<16 | (b>>8)<<8 | c>>8
	}
	base := pixel(idle)
	selected := pixel(active)
	view.Move(80, idle.Y+idle.H/2)
	if got := pixel(idle); got != 0xe4e7e9 || got == base {
		t.Fatalf("hover #%06x, base #%06x", got, base)
	}
	view.Move(80, active.Y+active.H/2)
	if pixel(idle) != base || pixel(active) != selected || selected != 0xdceff1 {
		t.Fatalf("hover exit: idle #%06x, active #%06x", pixel(idle), pixel(active))
	}
}

func TestDesktopTransportModes(t *testing.T) {
	w := &desktopWorkspace{session: desktopSessionForm{open: true, protocol: "SFTP", auth: "密码", port: "22", frp: tunnel.Config{Shared: true, Protocol: "quic"}}}
	view := ui.NewTester(func(c *ui.Context) { c.SetTheme(desktopTheme); w.sessionDialog(c) }, 1120, 768)
	for _, step := range []struct{ click, show, hide string }{{"FRP 自动", "STCP 备用代理名称", "主机"}, {"FRP XTCP", "XTCP 代理名称", "STCP 备用代理名称"}, {"FRP STCP", "STCP 代理名称", "XTCP 代理名称"}, {"直接连接", "主机", "FRP 隧道"}} {
		if err := view.Click(step.click); err != nil {
			t.Fatal(err, view.Texts())
		}
		if !view.HasText(step.show) || view.HasText(step.hide) {
			t.Fatal(step, view.Texts())
		}
	}
}

func TestDesktopFRPNodeAndStatus(t *testing.T) {
	w := &desktopWorkspace{}
	w.nodes.list = []tunnel.NodeInfo{{Node: tunnel.Node{ID: "id", Name: "公司公网服务器", Host: "frp.example.com", Port: 7000, TLS: true}, References: 3}}
	w.nodes.open = true
	w.nodes.selectNode("id")
	view := ui.NewTester(func(c *ui.Context) { c.SetTheme(desktopTheme); w.nodeDialog(c) }, 1024, 740)
	if !view.HasText("管理 FRP 节点") || !view.HasText("公司公网服务器") {
		t.Fatal(view.Texts())
	}
	if err := view.Click("＋ 新增节点"); err != nil {
		t.Fatal(err)
	}
	if w.nodes.current.ID != "" || !w.nodes.current.TLS {
		t.Fatal("invalid new node")
	}
	if err := view.Click("公司公网服务器"); err != nil {
		t.Fatal(err)
	}
	if w.nodes.current.ID != "id" {
		t.Fatal("not selected")
	}
	p := newDesktopPanel(desktopLocation{provider: "p"})
	w.providers = []core.ProviderInfo{{ID: "p", Name: "RK3576-001", Route: &tunnel.Route{Path: "stcp", Mode: "auto", Node: "公司公网服务器", Proxy: "device-s"}}}
	view = ui.NewTester(func(c *ui.Context) {
		c.SetTheme(desktopTheme)
		ui.Row(c).Padding(300, 0, 0, 40).Children(func() { w.routeStatus(c, p) })
	}, 750, 400)
	if err := view.Click("SFTP · FRP 中转  ﹀"); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("device-s") {
		t.Fatal(view.Texts())
	}
}
