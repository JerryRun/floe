package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/fatedier/frp/client"
	v1 "github.com/fatedier/frp/pkg/config/v1"
	libio "github.com/fatedier/golib/io"
)

// Manager owns one control connection per effective node configuration. A
// session edit cannot retarget a running transfer or an existing terminal.
type Manager struct {
	mu     sync.Mutex
	nodes  map[Node]*controller
	next   uint64
	closed bool
}

type controller struct {
	service *client.Service
	done    <-chan struct{}
	tunnels map[Config]*lease
}

type lease struct {
	pool     *Manager
	node     Node
	cfg      Config
	ctrl     *controller
	visitors []v1.VisitorConfigurer
	x, s     *inlet
	listener net.Listener
	refs     int
	idle     *time.Timer
}

func (c *controller) update() error {
	var visitors []v1.VisitorConfigurer
	for _, l := range c.tunnels {
		visitors = append(visitors, l.visitors...)
	}
	return c.service.UpdateAllConfigurer(nil, visitors)
}

func (m *Manager) acquire(n Node, c Config) (*lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, net.ErrClosed
	}
	if m.nodes == nil {
		m.nodes = make(map[Node]*controller)
	}
	ctrl := m.nodes[n]
	if ctrl != nil {
		select {
		case <-ctrl.done:
			m.stop(ctrl)
			delete(m.nodes, n)
			ctrl = nil
		default:
		}
	}
	if ctrl != nil {
		if l := ctrl.tunnels[c]; l != nil {
			l.retain()
			return l, nil
		}
	}
	if c.Port != 0 { // Do not let an idle session reserve a manually assigned port after an edit.
		for _, old := range m.nodes {
			for _, l := range old.tunnels {
				if l.cfg.Port == c.Port && l.refs == 0 {
					l.remove()
				}
			}
		}
		ctrl = m.nodes[n]
	}
	if ctrl == nil {
		svc, done, err := start(n)
		if err != nil {
			return nil, err
		}
		ctrl = &controller{service: svc, done: done, tunnels: make(map[Config]*lease)}
		m.nodes[n] = ctrl
	}
	m.next++
	l := &lease{pool: m, node: n, cfg: c, ctrl: ctrl, refs: 1}
	ctrl.tunnels[c] = l
	for _, kind := range []string{"xtcp", "stcp"} {
		if c.Mode != kind && c.Mode != "auto" {
			continue
		}
		i := newInlet()
		if kind == "xtcp" {
			l.x = i
		} else {
			l.s = i
		}
		l.visitors = append(l.visitors, visitor(fmt.Sprintf("floe-%d-%s", m.next, kind), kind, c, i))
	}
	if err := ctrl.update(); err != nil {
		l.remove()
		return nil, err
	}
	return l, nil
}

func (l *lease) retain() {
	if l.idle != nil {
		l.idle.Stop()
		l.idle = nil
	}
	l.refs++
}

func (l *lease) remove() {
	if l.idle != nil {
		l.idle.Stop()
	}
	if l.listener != nil {
		l.listener.Close()
	}
	delete(l.ctrl.tunnels, l.cfg)
	if len(l.ctrl.tunnels) == 0 {
		delete(l.pool.nodes, l.node)
		l.ctrl.service.Close()
	} else {
		_ = l.ctrl.update()
	}
}

func (l *lease) release(idle time.Duration) {
	m := l.pool
	m.mu.Lock()
	defer m.mu.Unlock()
	l.refs--
	if l.refs != 0 || l.ctrl.tunnels[l.cfg] != l {
		return
	}
	if idle == 0 {
		l.remove()
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(idle, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if l.idle == timer && l.refs == 0 && l.ctrl.tunnels[l.cfg] == l {
			l.remove()
		}
	})
	l.idle = timer
}

func (m *Manager) stop(c *controller) {
	for _, l := range c.tunnels {
		if l.idle != nil {
			l.idle.Stop()
		}
		if l.listener != nil {
			l.listener.Close()
		}
	}
	clear(c.tunnels)
	c.service.Close()
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, c := range m.nodes {
		m.stop(c)
	}
	clear(m.nodes)
}

func (l *lease) dial(ctx context.Context) (net.Conn, *Route, error) {
	c := l.cfg
	route := &Route{Node: l.node.Name, Address: l.node.Address(), Mode: c.Mode, Path: "xtcp", Proxy: c.XName}
	var primary error
	if l.x != nil {
		timeout := 21 * time.Second
		if c.Mode == "auto" {
			timeout = time.Duration(c.TimeoutMS) * time.Millisecond
		}
		conn, err := l.x.dial(ctx, l.ctrl.done, timeout)
		if err == nil {
			return conn, route, nil
		}
		primary = fmt.Errorf("XTCP [%s]：%w", c.XName, err)
		if l.s == nil || ctx.Err() != nil {
			return nil, nil, primary
		}
	}
	route.Path, route.Proxy = "stcp", c.SName
	conn, err := l.s.dial(ctx, l.ctrl.done, 14*time.Second)
	if err != nil {
		secondary := fmt.Errorf("STCP [%s]：%w", c.SName, err)
		if primary != nil {
			return nil, nil, fmt.Errorf("%w；%w", primary, secondary)
		}
		return nil, nil, secondary
	}
	return conn, route, nil
}

type leasedConn struct {
	net.Conn
	lease *lease
	once  sync.Once
}

func (c *leasedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.lease.release(time.Minute) })
	return err
}

// Dial keeps SFTP entirely in-process. The kernel assigns the loopback port
// atomically for OpenSSH; each accepted terminal holds its own reference.
func (m *Manager) Dial(ctx context.Context, n Node, c Config) (net.Conn, *Route, int, error) {
	if err := n.Validate(); err != nil {
		return nil, nil, 0, err
	}
	if err := c.Normalize(); err != nil {
		return nil, nil, 0, err
	}
	l, err := m.acquire(n, c)
	if err != nil {
		return nil, nil, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	conn, route, err := l.dial(ctx)
	if err != nil {
		l.release(0)
		return nil, nil, 0, err
	}
	port, err := l.listen()
	if err != nil {
		conn.Close()
		l.release(0)
		return nil, nil, 0, err
	}
	return &leasedConn{Conn: conn, lease: l}, route, port, nil
}

func (l *lease) listen() (int, error) {
	l.pool.mu.Lock()
	defer l.pool.mu.Unlock()
	if l.ctrl.tunnels[l.cfg] != l {
		return 0, net.ErrClosed
	}
	if l.listener == nil {
		ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(l.cfg.Port)))
		if err != nil {
			return 0, errors.New("本地 FRP 端口不可用，请选择自动分配或其他端口")
		}
		l.listener = ln
		go l.serve(ln)
	}
	return l.listener.Addr().(*net.TCPAddr).Port, nil
}

func (l *lease) serve(ln net.Listener) {
	for {
		local, err := ln.Accept()
		if err != nil {
			return
		}
		l.pool.mu.Lock()
		if l.ctrl.tunnels[l.cfg] != l {
			l.pool.mu.Unlock()
			local.Close()
			return
		}
		l.retain()
		l.pool.mu.Unlock()
		go func() {
			defer l.release(time.Minute)
			defer local.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 48*time.Second)
			defer cancel()
			remote, _, err := l.dial(ctx)
			if err == nil {
				libio.Join(local, remote)
			}
		}()
	}
}
