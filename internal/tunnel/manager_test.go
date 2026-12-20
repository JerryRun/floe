package tunnel

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestRejectInvalidConfig(t *testing.T) {
	for _, cfg := range []Config{{Mode: "tcp"}, {Mode: "auto", XName: "x", SName: "x", Shared: true, XKey: "key"}, {Mode: "auto", XName: "x", XKey: "k", SName: "s"}, {Mode: "xtcp", XName: "x", XKey: "k", Protocol: "bad"}, {Mode: "stcp", SName: "s", SKey: "k", Port: 70000}, {Mode: "auto", TimeoutMS: -1, XName: "x", XKey: "k", Shared: true, SName: "s"}} {
		if cfg.Normalize() == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestStreamReadinessAndFallback(t *testing.T) {
	x, s := newInlet(), newInlet()
	done := make(chan struct{})
	cfg := Config{Mode: "auto", XName: "x", SName: "s", TimeoutMS: 15}
	l := lease{ctrl: &controller{done: done}, cfg: cfg, x: x, s: s}
	(&bridge{x, func(c net.Conn) {}}).Start() // a local accept is not a successful hole punch
	(&bridge{s, func(c net.Conn) { go func() { defer c.Close(); c.Write([]byte("a")) }() }}).Start()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	conn, r, err := l.dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if r.Path != "stcp" || r.Proxy != "s" {
		t.Fatal(r)
	}
	buf := make([]byte, 1)
	if _, err := conn.Read(buf); err != nil || buf[0] != 'a' {
		t.Fatal("lost first byte", err)
	}
}

func TestLoopbackPortAndCleanup(t *testing.T) {
	var m Manager
	defer m.Close()
	n := Node{Name: "local", Host: "127.0.0.1", Port: 1}
	c := Config{Mode: "stcp", SName: "demo", SKey: "dummy"}
	// Use an actual listener but no external node to test reference accounting.
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	n.Port = server.Addr().(*net.TCPAddr).Port
	l, err := m.acquire(n, c)
	if err != nil {
		t.Fatal(err)
	}
	port, err := l.listen()
	if err != nil {
		t.Fatal(err)
	}
	host, _, _ := net.SplitHostPort(l.listener.Addr().String())
	if host != "127.0.0.1" {
		t.Fatal(host)
	}
	other, err := m.acquire(n, c)
	if err != nil || other != l {
		t.Fatal("visitor not shared")
	}
	l.release(0)
	if _, err := other.listen(); err != nil {
		t.Fatal(err)
	}
	other.release(0)
	if len(m.nodes) != 0 {
		t.Fatal("node retained")
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
}
