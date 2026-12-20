package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"floe/internal/core"
	"floe/internal/tunnel"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const nodeEndpoint = "/api/v1/frp/nodes"

type desktopNodes struct {
	open, busy, advanced bool
	list                 []tunnel.NodeInfo
	current              tunnel.NodeInfo
	port, result, err    string
}

func sessionHint(p core.ProviderInfo) string {
	if p.Route != nil {
		return providerLabel(p) + " · " + p.Route.Label() + " · " + p.Route.Proxy
	}
	if p.FRPMode != "" {
		return providerLabel(p) + " · FRP " + strings.ToUpper(p.FRPMode) + " · " + p.Location
	}
	return providerLabel(p) + " · " + p.Host
}

func transportHeading(c *ui.Context, label string) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontWeight(600).TextColor(c.Theme().Accent)
		ui.Column(c).Grow(1).Height(1).Background(c.Theme().Border)
	})
}

func nodeLabel(n tunnel.NodeInfo) string { return n.Name + "  ·  " + n.Address() }
func (w *desktopWorkspace) selectSessionNode(id string) {
	w.session.nodeLabel = "请先添加 FRP 节点"
	w.session.frp.NodeID = ""
	for _, n := range w.nodes.list {
		if id == "" || n.ID == id {
			w.session.nodeLabel = nodeLabel(n)
			w.session.frp.NodeID = n.ID
			return
		}
	}
}

func advancedButton(c *ui.Context, show *bool) {
	text := "▸ 高级设置"
	if *show {
		text = "▾ 高级设置"
	}
	if ui.Button(c, text).Height(23).Width(92).Padding(0).Background(ui.Transparent).Border(0, ui.Transparent).TextColor(c.Theme().Accent).Clicked() {
		*show = !*show
	}
}

func transportPair(c *ui.Context, left, right func()) {
	ui.Row(c).Gap(14).FillWidth().AlignItems(ui.End).Children(func() {
		for _, field := range []func(){left, right} {
			ui.Column(c).Width(0).Grow(1).MinWidth(0).Children(field)
		}
	})
}

func (w *desktopWorkspace) sessionTransport(c *ui.Context, f *desktopSessionForm) {
	cfg := &f.frp
	ftp := f.protocol == "FTP"
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, "连接方式").FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Row(c).FillWidth().Children(func() {
			for i, mode := range []string{"", "auto", "xtcp", "stcp"} {
				label := []string{"直接连接", "FRP 自动", "FRP XTCP", "FRP STCP"}[i]
				active := cfg.Mode == mode
				if active {
					label = "✓  " + label
				}
				b := desktopDialogButton(c, label, false, ftp && i != 0).Width(0).Grow(1).Height(32).AccessSelected(active)
				if active {
					b.Background(ui.Hex("#dceff1")).TextColor(ui.Hex("#106973")).BorderColor(c.Theme().Accent)
				} else if b.Hovered() {
					b.Background(c.Theme().SurfaceHover)
				}
				if b.Clicked() {
					cfg.Mode = mode
					f.err, f.result = "", ""
				}
			}
		})
		hint := map[string]string{"": "使用主机地址和端口，也可填写已有的 TCP 映射地址。", "auto": "优先尝试 XTCP 直连，超时后改用 STCP 中转。两个代理需指向同一 SSH 服务。", "xtcp": "仅尝试 P2P 直连，网络不支持打洞时连接将失败。", "stcp": "通过 FRP 节点中转数据，无需在公网开放 SSH 端口。"}[cfg.Mode]
		if ftp {
			hint = "FTP 仅支持直接连接。如需使用 FRP，请选择 SFTP。"
		}
		ui.Text(c, hint).FontSize(12).TextColor(c.Theme().TextMuted)
	})
	if cfg.Mode == "" {
		ui.Row(c).Gap(12).Children(func() {
			ui.Column(c).Width(0).Grow(1).Children(func() { desktopField(c, "主机", &f.request.Host).Placeholder("192.168.1.20") })
			ui.Column(c).Width(120).Children(func() { desktopField(c, "端口", &f.port) })
		})
		return
	}
	transportHeading(c, "FRP 隧道")
	ui.Column(c).FillWidth().Children(func() {
		desktopFieldLabel(c, "FRP 节点")
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			labels := make([]string, len(w.nodes.list))
			for i, n := range w.nodes.list {
				labels[i] = nodeLabel(n)
			}
			if len(labels) == 0 {
				ui.Text(c, "请先添加 FRP 节点").Grow(1).TextColor(c.Theme().TextMuted)
			} else if ui.Select(c, &f.nodeLabel, labels).Label("FRP 节点").Width(0).Grow(1).Height(29).Background(c.Theme().Background).Changed() {
				if i := slices.Index(labels, f.nodeLabel); i >= 0 {
					cfg.NodeID = w.nodes.list[i].ID
				}
			}
			if desktopDialogButton(c, "管理节点", false, f.busy).Height(29).Clicked() {
				w.manageNodes()
			}
		})
	})
	secret := func(label string, key *string, saved bool) {
		hint := "输入访问密钥"
		if saved {
			hint = "已保存，留空不修改"
		}
		desktopField(c, label, key).Password().Placeholder(hint)
	}
	ui.Text(c, "代理名称填写 serverName（FRP 管理器的「域名」列），不是本地 Visitor 名称。").FontSize(12).TextColor(c.Theme().TextMuted)
	if cfg.Mode != "stcp" {
		transportPair(c, func() { desktopField(c, "XTCP 代理名称", &cfg.XName) }, func() { secret("XTCP 访问密钥", &cfg.XKey, f.request.FRP != nil && f.request.FRP.XName != "") })
	}
	if cfg.Mode != "xtcp" {
		transportPair(c, func() {
			label := "STCP 代理名称"
			if cfg.Mode == "auto" {
				label = "STCP 备用代理名称"
			}
			desktopField(c, label, &cfg.SName)
		}, func() {
			if cfg.Mode == "auto" {
				ui.Checkbox(c, &cfg.Shared, "与 XTCP 使用相同的访问密钥").Height(29).FontSize(12)
			} else {
				secret("STCP 访问密钥", &cfg.SKey, f.request.FRP != nil && f.request.FRP.SName != "")
			}
		})
		if cfg.Mode == "auto" && !cfg.Shared {
			ui.Column(c).FillWidth().Children(func() { secret("STCP 访问密钥", &cfg.SKey, f.request.FRP != nil && f.request.FRP.SName != "") })
		}
	}
	advancedButton(c, &f.advanced)
	if !f.advanced {
		return
	}
	transportPair(c, func() { desktopField(c, "代理所属用户", &cfg.ServerUser).Placeholder("默认使用节点用户") }, func() {
		desktopField(c, "本地监听端口", &f.bind).Placeholder("自动分配，仅本机可访问")
	})
	if cfg.Mode != "stcp" {
		transportPair(c, func() {
			desktopFieldLabel(c, "P2P 传输协议")
			proto := strings.ToUpper(cfg.Protocol)
			if ui.Select(c, &proto, []string{"QUIC", "KCP"}).FillWidth().Height(29).Changed() {
				cfg.Protocol = strings.ToLower(proto)
			}
		}, func() {
			if cfg.Mode == "auto" {
				desktopField(c, "P2P 等待时间（毫秒）", &f.wait)
			}
		})
		ui.Checkbox(c, &cfg.KeepOpen, "保持 P2P 隧道在线").FontSize(12)
	}
	ui.Checkbox(c, &cfg.Compression, "启用 FRP 压缩").FontSize(12)
}

func (w *desktopWorkspace) testSession(req core.ConnectRequest, out *core.ProviderInfo) error {
	req.Fingerprint = ""
	probe := func() error {
		body := struct {
			core.ConnectRequest
			Key []byte `json:"test_key,omitempty"`
		}{req, req.TestKey}
		return w.client.request(w.ctx, http.MethodPost, "/api/v1/sessions/test", body, out)
	}
	err := probe()
	var failure *desktopAPIError
	if !errors.As(err, &failure) || failure.Code != "HOST_KEY_UNKNOWN" {
		return err
	}
	answer, err := w.ask(mygo.MessageOptions{Type: mygo.MessageWarning, Message: "核对 SSH 主机指纹", Detail: failure.Fingerprint, Buttons: []string{"取消", "仅本次测试信任"}, DefaultButton: 0, CancelButton: 0})
	if err != nil {
		return err
	}
	if answer != 1 {
		return errors.New("已取消测试")
	}
	req.Fingerprint = failure.Fingerprint
	return probe()
}

func (n *desktopNodes) selectNode(id string) {
	n.current = tunnel.NodeInfo{Node: tunnel.Node{Port: 7000, TLS: true}}
	for _, item := range n.list {
		if item.ID == id {
			n.current = item
			break
		}
	}
	n.port = strconv.Itoa(n.current.Port)
	n.err, n.result = "", ""
	n.advanced = false
}

func (w *desktopWorkspace) manageNodes() {
	w.nodes = desktopNodes{open: true, busy: true}
	w.nodeRequest("list")
}

func (w *desktopWorkspace) nodeRequest(action string) {
	n := &w.nodes
	node := n.current.Node
	node.VerifyTLS = node.TLS && node.VerifyTLS
	node.Port, _ = strconv.Atoi(n.port)
	n.busy = true
	n.err, n.result = "", ""
	if action == "test" {
		n.result = "正在连接 FRP 节点…"
	}
	go func() {
		var list []tunnel.NodeInfo
		var saved tunnel.NodeInfo
		var err error
		switch action {
		case "test":
			err = w.client.request(w.ctx, http.MethodPost, nodeEndpoint+"/test", node, nil)
		case "save":
			err = w.client.request(w.ctx, http.MethodPost, nodeEndpoint, node, &saved)
		case "delete":
			var answer int
			answer, err = w.ask(mygo.MessageOptions{Type: mygo.MessageWarning, Message: "删除节点 " + node.Name + "？", Buttons: []string{"取消", "删除"}, CancelButton: 0, DefaultButton: 0})
			if err == nil && answer == 1 {
				err = w.client.request(w.ctx, http.MethodDelete, nodeEndpoint+"/"+url.PathEscape(node.ID), nil, nil)
			} else if err == nil {
				w.window.Update(func() { n.busy = false })
				return
			}
		}
		if err == nil && action != "test" {
			err = w.client.request(w.ctx, http.MethodGet, nodeEndpoint, nil, &list)
		}
		w.window.Update(func() {
			n.busy = false
			n.result = ""
			if err != nil {
				n.err = err.Error()
				return
			}
			if action == "test" {
				n.result = "节点可用，认证成功。"
				return
			}
			n.list = list
			if action == "save" {
				w.selectSessionNode(saved.ID)
				n.open = false
				n.current.Token = ""
				return
			}
			id := w.session.frp.NodeID
			if !w.session.open || id == "" || action == "delete" {
				id = ""
				if len(list) > 0 {
					id = list[0].ID
				}
			}
			n.selectNode(id)
			if action == "delete" && w.session.frp.NodeID == node.ID {
				w.selectSessionNode(id)
			}
		})
	}()
}

func (w *desktopWorkspace) nodeDialog(c *ui.Context) {
	n := &w.nodes
	item := &n.current
	desktopDialog(c, &n.open, "管理 FRP 节点", 734, n.busy, func() {
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(16).Disabled(n.busy).Children(func() {
			ui.Column(c).Width(210).Background(ui.Hex("#f7f9fa")).Children(func() {
				ui.Row(c).Height(39).Padding(0, 8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "节点列表").Bold().Grow(1)
					if desktopDialogButton(c, "＋ 新增节点", false, n.busy).Clicked() {
						n.selectNode("")
					}
				})
				ui.Scroll(c).MaxHeight(350).Children(func() {
					ui.Column(c).FillWidth().Children(func() {
						for _, entry := range n.list {
							row := ui.Button(c, "").Label(entry.Name).Key(entry.ID).FillWidth().Height(58).Padding(5, 10).Border(0, ui.Transparent).Background(ui.Transparent)
							if entry.ID == item.ID {
								row.Background(ui.Hex("#dceff1")).BorderWidth(0, 0, 0, 3).BorderColor(c.Theme().Accent)
							} else if row.Hovered() {
								row.Background(ui.Hex("#e4e7e9"))
							}
							row.Children(func() {
								ui.Column(c).FillWidth().Gap(4).Children(func() {
									ui.Text(c, entry.Name).Bold().SingleLine()
									ui.Text(c, entry.Address()).SingleLine().FontSize(12).TextColor(c.Theme().TextMuted)
								})
							})
							if row.Clicked() {
								n.selectNode(entry.ID)
							}
						}
					})
				})
			})
			ui.Column(c).Width(0).Grow(1).Gap(10).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Children(func() { desktopField(c, "节点名称", &item.Name).Placeholder("公司公网服务器") })
				ui.Row(c).Gap(12).Children(func() {
					ui.Column(c).Width(0).Grow(1).Children(func() { desktopField(c, "服务器地址", &item.Host).Placeholder("frp.example.com") })
					ui.Column(c).Width(88).Children(func() { desktopField(c, "端口", &n.port) })
				})
				transportPair(c, func() {
					desktopFieldLabel(c, "认证方式")
					ui.Text(c, "Token").Height(29).FillWidth().Border(1, c.Theme().Border).Padding(5, 7)
				}, func() { desktopField(c, "FRP 用户（选填）", &item.User) })
				ui.Column(c).Children(func() {
					hint := "输入节点认证令牌"
					if item.HasToken {
						hint = "已保存，留空不修改"
					}
					desktopField(c, "认证令牌（Token）", &item.Token).Password().Placeholder(hint)
				})
				ui.Checkbox(c, &item.TLS, "启用 TLS 加密").FontSize(12)
				advancedButton(c, &n.advanced)
				if n.advanced {
					ui.Checkbox(c, &item.VerifyTLS, "使用系统 CA 校验 FRP 服务器证书").Disabled(!item.TLS).FontSize(12)
					ui.Column(c).Children(func() { desktopField(c, "STUN 服务器", &item.STUN).Placeholder("使用默认地址") })
				}
				hint := "多个会话可共用此节点，代理名称和访问密钥在会话中填写。"
				if item.References > 0 {
					hint = fmt.Sprintf("此节点已关联 %d 个会话。修改将在这些会话下次连接时生效。", item.References)
				}
				ui.Text(c, hint).FontSize(12).Padding(9).Background(ui.Hex("#edf5f6")).TextColor(ui.Hex("#385960"))
				if n.err != "" {
					ui.Text(c, n.err).TextColor(c.Theme().Danger)
				}
				if n.result != "" {
					ui.Text(c, n.result).TextColor(c.Theme().Accent)
				}
			})
		})
	}, func() {
		if desktopDialogButton(c, "测试节点", false, n.busy).Clicked() {
			w.nodeRequest("test")
		}
		if item.ID != "" && desktopDialogButton(c, "删除节点", false, n.busy || item.References > 0).Clicked() {
			w.nodeRequest("delete")
		}
		ui.Column(c).Grow(1)
		if desktopDialogButton(c, "取消", false, n.busy).Clicked() {
			n.open = false
		}
		label := "保存"
		if w.session.open {
			label = "保存并使用"
		}
		if desktopDialogButton(c, label, true, n.busy).Clicked() {
			w.nodeRequest("save")
		}
	})
	if !n.open {
		item.Token = ""
	}
}

func (w *desktopWorkspace) routeStatus(c *ui.Context, p *desktopPanel) {
	for _, provider := range w.providers {
		if provider.ID != p.location.provider || provider.Route == nil {
			continue
		}
		r := provider.Route
		color, label, via, note := c.Theme().Accent, "P2P 直连", "", "文件数据在本机与设备之间直接传输。"
		if r.Path == "stcp" {
			color, label, via, note = ui.Hex("#905614"), "中转", r.Node+"  →  ", "文件数据通过 FRP 节点中转。"
			if r.Mode == "auto" {
				note = "P2P 未建立，已自动切换至 STCP 中转。"
			}
		}
		button := ui.Button(c, "SFTP · FRP "+label+"  ﹀").Height(21).Padding(0, 4).FontSize(12).Background(ui.Transparent).TextColor(color).Border(0, ui.Transparent)
		if button.Clicked() {
			p.routeOpen = !p.routeOpen
		}
		ui.PopoverBase(c, button, &p.routeOpen, func(popup ui.Element) {
			styleDirectoryPopup(popup, 380)
			popup.Padding(14).Gap(10)
			ui.Text(c, "连接详情").Bold()
			ui.Text(c, "本机  →  "+via+provider.Name).FillWidth().Padding(12).Background(ui.Hex("#f7fafb")).TextColor(c.Theme().Accent)
			kind := r.Label()
			if r.Mode == "auto" {
				kind = "FRP 自动 · " + kind
			}
			for _, row := range [][2]string{{"连接方式", kind}, {"FRP 节点", r.Address}, {"当前代理", r.Proxy}} {
				ui.Row(c).Children(func() {
					ui.Text(c, row[0]).Width(83).TextColor(c.Theme().TextMuted)
					ui.Text(c, row[1]).SingleLine().Grow(1).Tooltip(row[1])
				})
			}
			ui.Text(c, note).TextColor(color).FontSize(12)
		})
		return
	}
	p.routeOpen = false
}

// Each workspace renews only its own open FRP tabs. Closing one window
// must not stop a browser tab or an active background transfer.
func (w *desktopWorkspace) watchTunnels() {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-tick.C:
			w.window.Update(func() {
				ids := make(map[string]bool)
				for _, tabs := range w.tabs {
					for _, p := range tabs {
						ids[p.location.provider] = true
					}
				}
				for _, p := range w.previews {
					ids[p.provider] = true
				}
				var active []string
				for _, p := range w.providers {
					if p.Route != nil && ids[p.ID] {
						active = append(active, p.ID)
					}
				}
				if len(active) > 0 {
					go func() { _ = w.client.request(w.ctx, http.MethodPost, "/api/v1/frp/active", active, nil) }()
				}
			})
		}
	}
}
