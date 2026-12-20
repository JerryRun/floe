package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/fatedier/frp/client"
	"github.com/fatedier/frp/pkg/config/source"
	v1 "github.com/fatedier/frp/pkg/config/v1"
	plugin "github.com/fatedier/frp/pkg/plugin/visitor"
	frplog "github.com/fatedier/frp/pkg/util/log"
	"github.com/fatedier/golib/log"
)

const pluginName = "floe_stream"

// A visitor plugin is the public frpc hook for handing a stream to a visitor.
// The same inlet survives controller reconnects, unlike the plugin instance.
type inlet struct {
	mu      sync.Mutex
	active  *bridge
	changed chan struct{}
}

func newInlet() *inlet                          { return &inlet{changed: make(chan struct{})} }
func (*inlet) Complete()                        {}
func (i *inlet) Clone() v1.VisitorPluginOptions { return i }

type bridge struct {
	in   *inlet
	send func(net.Conn)
}

func init() {
	// Do not print raw frps messages to Floe's stdout (also used by ASKPASS).
	frplog.Logger = frplog.Logger.WithOptions(log.WithOutput(io.Discard))
	plugin.Register(pluginName, func(p plugin.PluginContext, o v1.VisitorPluginOptions) (plugin.Plugin, error) {
		return &bridge{o.(*inlet), p.SendConnToVisitor}, nil
	})
}

func (*bridge) Name() string { return pluginName }
func (b *bridge) Start() {
	i := b.in
	i.mu.Lock()
	defer i.mu.Unlock()
	i.active = b
	close(i.changed)
	i.changed = make(chan struct{})
}

func (b *bridge) Close() error {
	i := b.in
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.active == b {
		i.active = nil
	}
	return nil
}

func (i *inlet) wait(ctx context.Context, done <-chan struct{}, conn net.Conn) error {
	for {
		i.mu.Lock()
		if i.active != nil {
			if conn != nil {
				i.active.send(conn)
			}
			i.mu.Unlock()
			return nil
		}
		ready := i.changed
		i.mu.Unlock()
		select {
		case <-ctx.Done():
			return errors.New("等待 FRP 节点超时，请检查服务器地址和网络")
		case <-done:
			return errors.New("FRP 登录失败，请检查节点地址、TLS 和 Token")
		case <-ready:
		}
	}
}

// Both official visitors call Join only after establishing the remote stream.
// Signal that boundary, not a local TCP accept, so automatic mode can report
// the actual route and never replay any SSH bytes on a different connection.
type stream struct {
	net.Conn
	once  sync.Once
	ready chan error
}

func (s *stream) signal(err error)            { s.once.Do(func() { s.ready <- err }) }
func (s *stream) Read(p []byte) (int, error)  { s.signal(nil); return s.Conn.Read(p) }
func (s *stream) Write(p []byte) (int, error) { s.signal(nil); return s.Conn.Write(p) }
func (s *stream) Close() error                { return s.CloseWithError(net.ErrClosed) }
func (s *stream) CloseWithError(err error) error {
	s.signal(visitorFailure(err))
	return s.Conn.Close()
}

// frps can return arbitrary text. Map known errors to safe diagnostics instead
// of forwarding the server response to the UI or the persistent activity log.
func visitorFailure(err error) error {
	if err == nil {
		return net.ErrClosed
	}
	msg := err.Error()
	switch {
	case strings.HasSuffix(msg, "open tunnel timeout"):
		return errors.New("P2P 打洞超时")
	case strings.HasSuffix(msg, "] doesn't exist"):
		return errors.New("代理未注册或已离线，请核对 serverName 和代理所属用户")
	case strings.HasSuffix(msg, "] auth failed"):
		return errors.New("代理认证失败，请核对访问密钥 secretKey")
	case strings.HasSuffix(msg, "] not allowed"):
		return errors.New("当前 FRP 用户无访问权限，请核对 allowUsers")
	case strings.HasPrefix(msg, "start new visitor connection error:"):
		return errors.New("节点拒绝访问，请核对 serverName、访问密钥和用户权限")
	case strings.HasPrefix(msg, "connect to server error:"):
		return errors.New("无法连接 FRP 节点")
	default:
		return errors.New("隧道未建立，请检查代理配置和网络")
	}
}

func (i *inlet) dial(ctx context.Context, done <-chan struct{}, timeout time.Duration) (net.Conn, error) {
	local, remote := net.Pipe()
	s := &stream{Conn: remote, ready: make(chan error, 1)}
	if err := i.wait(ctx, done, s); err != nil {
		local.Close()
		remote.Close()
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var err error
	select {
	case err = <-s.ready:
		if err == nil {
			return local, nil
		}
	case <-ctx.Done():
		err = ctx.Err()
	case <-timer.C:
		err = fmt.Errorf("等待 %v 超时", timeout)
	case <-done:
		err = errors.New("FRP 节点连接已关闭")
	}
	local.Close()
	remote.Close()
	return nil, err
}

func visitor(name, kind string, c Config, i *inlet) v1.VisitorConfigurer {
	base := v1.VisitorBaseConfig{Name: name, Type: kind, ServerUser: c.ServerUser, BindPort: -1,
		Transport: v1.VisitorTransport{UseCompression: c.Compression}, Plugin: v1.TypedVisitorPluginOptions{Type: pluginName, VisitorPluginOptions: i}}
	var v v1.VisitorConfigurer
	if kind == "stcp" {
		base.ServerName, base.SecretKey = c.SName, c.SKey
		if c.Shared {
			base.SecretKey = c.XKey
		}
		v = &v1.STCPVisitorConfig{VisitorBaseConfig: base}
	} else {
		base.ServerName, base.SecretKey = c.XName, c.XKey
		v = &v1.XTCPVisitorConfig{VisitorBaseConfig: base, Protocol: c.Protocol, KeepTunnelOpen: c.KeepOpen}
	}
	v.Complete()
	return v
}

func start(n Node) (*client.Service, <-chan struct{}, error) {
	common := &v1.ClientCommonConfig{User: n.User, ServerAddr: n.Host, ServerPort: n.Port, NatHoleSTUNServer: n.STUN}
	common.Auth.Token = n.Token
	common.Transport.TLS.Enable = &n.TLS
	common.Transport.TLS.UseSystemCa = n.VerifyTLS
	svc, err := client.NewService(client.ServiceOptions{
		Common: common, ConfigSourceAggregator: source.NewAggregator(nil),
		// Do not silently route node traffic through a process-wide HTTP proxy.
		ConnectorCreator: func(ctx context.Context, cfg *v1.ClientCommonConfig) client.Connector {
			direct := *cfg
			direct.Transport.ProxyURL = ""
			return client.NewConnector(ctx, &direct)
		},
	})
	if err != nil {
		return nil, nil, errors.New("FRP 客户端初始化失败")
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = svc.Run(context.Background()) }()
	return svc, done, nil
}

// A non-listening visitor starts after a successful login. No probe is sent to a device.
func TestNode(ctx context.Context, n Node) error {
	svc, done, err := start(n)
	if err != nil {
		return err
	}
	defer svc.Close()
	i := newInlet()
	if err := svc.UpdateAllConfigurer(nil, []v1.VisitorConfigurer{visitor("probe", "stcp", Config{SName: "probe"}, i)}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return i.wait(ctx, done, nil)
}
