// Package tunnel adapts frpc visitors to Floe's SSH transport. No frpc files,
// admin server, remote port mappings or user-provided plugins are involved.
package tunnel

import (
	"errors"
	"net"
	"strconv"
	"strings"
)

type Node struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	User      string `json:"user,omitempty"`
	Token     string `json:"token,omitempty"`
	TLS       bool   `json:"tls"`
	VerifyTLS bool   `json:"verify_tls,omitempty"`
	STUN      string `json:"stun,omitempty"`
}

type NodeInfo struct {
	Node
	HasToken   bool `json:"has_token"`
	References int  `json:"references"`
}

func (n Node) Address() string { return net.JoinHostPort(n.Host, strconv.Itoa(n.Port)) }
func (n *Node) Validate() error {
	n.Name = strings.TrimSpace(n.Name)
	n.Host = strings.TrimSpace(n.Host)
	n.User = strings.TrimSpace(n.User)
	n.STUN = strings.TrimSpace(n.STUN)
	if n.Name == "" || n.Host == "" || strings.ContainsAny(n.Host, "/ @\r\n\t") || strings.Contains(n.Host, ":") && net.ParseIP(n.Host) == nil {
		return errors.New("请填写节点名称和服务器主机名或 IP（不含端口）")
	}
	if n.VerifyTLS && !n.TLS {
		return errors.New("校验服务器证书需要启用 TLS")
	}
	if n.Port < 1 || n.Port > 65535 {
		return errors.New("FRP 端口必须在 1–65535 之间")
	}
	if n.STUN != "" {
		h, p, err := net.SplitHostPort(n.STUN)
		port, _ := strconv.Atoi(p)
		if err != nil || h == "" || port < 1 || port > 65535 {
			return errors.New("STUN 地址应为 主机:端口")
		}
	}
	return nil
}

type Config struct {
	NodeID      string `json:"node_id"`
	Mode        string `json:"mode"`
	XName       string `json:"xtcp_name,omitempty"`
	SName       string `json:"stcp_name,omitempty"`
	XKey        string `json:"xtcp_key,omitempty"`
	SKey        string `json:"stcp_key,omitempty"`
	Shared      bool   `json:"shared"`
	ServerUser  string `json:"server_user,omitempty"`
	TimeoutMS   int    `json:"timeout_ms"`
	Protocol    string `json:"protocol"`
	Port        int    `json:"bind_port,omitempty"`
	KeepOpen    bool   `json:"keep_open,omitempty"`
	Compression bool   `json:"compression,omitempty"`
}

func (c *Config) Normalize() error {
	c.XName = strings.TrimSpace(c.XName)
	c.SName = strings.TrimSpace(c.SName)
	c.ServerUser = strings.TrimSpace(c.ServerUser)
	switch c.Mode {
	case "auto":
		if c.XName == c.SName {
			return errors.New("XTCP 和 STCP 代理名称不能相同")
		}
		if c.Shared {
			c.SKey = ""
		}
	case "xtcp":
		c.SName, c.SKey, c.Shared = "", "", false
	case "stcp":
		c.XName, c.XKey, c.Shared, c.KeepOpen = "", "", false, false
	default:
		return errors.New("FRP 连接方式无效")
	}
	if c.Mode != "stcp" && (c.XName == "" || c.XKey == "") {
		return errors.New("请填写 XTCP 代理名称和访问密钥")
	}
	if c.Mode != "xtcp" && (c.SName == "" || !c.Shared && c.SKey == "") {
		return errors.New("请填写 STCP 代理名称和访问密钥")
	}
	if c.TimeoutMS == 0 {
		c.TimeoutMS = 3000
	}
	if c.TimeoutMS < 1 || c.TimeoutMS > 20000 {
		return errors.New("打洞等待时间应为 1–20000 毫秒")
	}
	if c.Protocol == "" {
		c.Protocol = "quic"
	}
	if c.Protocol != "kcp" && c.Protocol != "quic" {
		return errors.New("请选择 QUIC 或 KCP")
	}
	if c.Port < 0 || c.Port > 65535 {
		return errors.New("本地端口无效")
	}
	return nil
}

func (c Config) Target() string {
	if c.Mode == "stcp" {
		return c.SName
	}
	return c.XName
}

type Route struct {
	Node    string `json:"node"`
	Address string `json:"address"`
	Mode    string `json:"mode"`
	Path    string `json:"path"`
	Proxy   string `json:"proxy"`
}

func (r Route) Label() string {
	if r.Path == "stcp" {
		return "STCP 中转"
	}
	return "XTCP 直连"
}
