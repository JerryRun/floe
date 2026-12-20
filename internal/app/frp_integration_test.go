package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"floe/internal/core"
	"floe/internal/tunnel"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// A local binding responder lets both ends discover the loopback address
// without making public STUN requests. Return both MAPPED and OTHER addresses.
func localSTUN(t *testing.T) string {
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	go func() {
		var data [512]byte
		for {
			n, peer, err := u.ReadFromUDP(data[:])
			if err != nil {
				return
			}
			if n < 20 {
				continue
			}
			resp := []byte{1, 1, 0, 24}
			resp = append(resp, data[4:20]...)
			for j, addr := range []*net.UDPAddr{peer, u.LocalAddr().(*net.UDPAddr)} {
				resp = binary.BigEndian.AppendUint16(resp, []uint16{1, 0x802c}[j])
				resp = append(resp, 0, 8, 0, 1)
				resp = binary.BigEndian.AppendUint16(resp, uint16(addr.Port))
				resp = append(resp, addr.IP.To4()...)
			}
			u.WriteToUDP(resp, peer)
		}
	}()
	return u.LocalAddr().String()
}

func localSSH(t *testing.T) (int, string) {
	return sshFixture(t, nil)
}

func sshFixture(t *testing.T, stallClose <-chan struct{}) (int, string) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if string(p) != "fixture-password" {
			return nil, errors.New("wrong password")
		}
		return nil, nil
	}}
	cfg.AddHostKey(key)
	handlers := sftp.InMemHandler()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				conn, ch, req, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(req)
				for incoming := range ch {
					channel, r, err := incoming.Accept()
					if err != nil {
						return
					}
					go func() {
						defer channel.Close()
						for request := range r {
							if request.Type != "subsystem" {
								request.Reply(false, nil)
								continue
							}
							request.Reply(true, nil)
							srv := sftp.NewRequestServer(channel, handlers)
							_ = srv.Serve()
							if stallClose != nil {
								<-stallClose
							}
							_ = srv.Close()
							return
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, ssh.FingerprintSHA256(key.PublicKey())
}

func localFRP(t *testing.T, frps, frpc string) (tunnel.Node, string) {
	t.Setenv("http_proxy", "")
	sshPort, fp := localSSH(t)
	stun := localSTUN(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	run := func(bin, config string) {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), bin, "-c", path)
		log := new(bytes.Buffer)
		cmd.Stdout = log
		cmd.Stderr = log
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cmd.Process.Kill()
			cmd.Wait()
			if t.Failed() {
				t.Log(log.String())
			}
		})
	}
	node := tunnel.Node{Name: "test", Host: "127.0.0.1", Port: port, STUN: stun, Token: "fixture-token", TLS: true}
	run(frps, fmt.Sprintf("bindAddr='127.0.0.1'\nbindPort=%d\nauth.token='fixture-token'\n", port))
	for i := 0; i < 60; i++ {
		if conn, err := net.DialTimeout("tcp", node.Address(), time.Second); err == nil {
			conn.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := tunnel.TestNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	run(frpc, fmt.Sprintf(`serverAddr='127.0.0.1'
serverPort=%d
auth.token='fixture-token'
natHoleStunServer='%s'
[[proxies]]
name='device-s'
type='stcp'
localIP='127.0.0.1'
localPort=%d
secretKey='fixture-key'
[[proxies]]
name='device-x'
type='xtcp'
localIP='127.0.0.1'
localPort=%d
secretKey='fixture-key'
`, port, stun, sshPort, sshPort))
	// Wait for actual proxy registration, not just the frps TCP listener.
	var probe tunnel.Manager
	defer probe.Close()
	for attempt := 0; attempt < 30; attempt++ {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		c, _, _, err := probe.Dial(ctx, node, tunnel.Config{Mode: "stcp", SName: "device-s", SKey: "fixture-key"})
		cancel()
		if err == nil {
			c.Close()
			return node, fp
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("fixture client did not register the proxy")
	return node, fp
}

func TestLocalFRP(t *testing.T) {
	frps, frpc := os.Getenv("FLOE_TEST_FRPS"), os.Getenv("FLOE_TEST_FRPC")
	if frps == "" || frpc == "" {
		t.Skip("set FLOE_TEST_FRPS and FLOE_TEST_FRPC for loopback integration")
	}
	node, fp := localFRP(t, frps, frpc)
	t.Run("visitor diagnostics", func(t *testing.T) {
		var pool tunnel.Manager
		defer pool.Close()
		for _, tc := range []struct{ proxy, want string }{{"device-stcp-visitor", "serverName"}, {"device-s", "secretKey"}} {
			cfg := tunnel.Config{Mode: "auto", XName: "absent", SName: tc.proxy, TimeoutMS: 150, XKey: "untrusted-key", Shared: true}
			conn, _, _, err := pool.Dial(t.Context(), node, cfg)
			if err == nil {
				conn.Close()
				t.Fatal("unexpected connection")
			}
			msg := err.Error()
			if !strings.Contains(msg, "XTCP [absent]") || !strings.Contains(msg, "STCP ["+tc.proxy+"]") || !strings.Contains(msg, tc.want) || strings.Contains(msg, cfg.XKey) {
				t.Errorf("incorrect diagnostic: %s", msg)
			}
		}
	})
	dir := t.TempDir()
	store, err := newSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.changeNode(node, false)
	if err != nil {
		t.Fatal(err)
	}
	m := core.NewManager()
	defer m.Close()
	s := Server{sessionStore: store, manager: m, connectProvider: m.Connect, activity: newActivityLog(dir), dataDir: dir}
	for _, tc := range []struct {
		mode, x, want string
		wait          int
	}{{"stcp", "", "stcp", 0}, {"auto", "absent", "stcp", 150}, {"xtcp", "device-x", "xtcp", 0}, {"auto", "device-x", "xtcp", 12000}} {
		t.Run(tc.mode+tc.want, func(t *testing.T) {
			cfg := tunnel.Config{Mode: tc.mode, NodeID: n.ID, XName: tc.x, SName: "device-s", Shared: tc.mode == "auto", XKey: "fixture-key", SKey: "fixture-key", TimeoutMS: tc.wait}
			p, err := store.Save(core.ConnectRequest{User: "tester", Password: "fixture-password", FRP: &cfg})
			if err != nil {
				t.Fatal(err)
			}
			call := func(f string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				s.api(w, httptest.NewRequest("POST", "/api/v1/connections/"+p.ID, bytes.NewBufferString(fmt.Sprintf(`{"fingerprint":%q}`, f))))
				return w
			}
			if w := call(""); w.Code != 409 || !bytes.Contains(w.Body.Bytes(), []byte(fp)) {
				t.Fatalf("first login: %d %s", w.Code, w.Body)
			}
			w := call(fp)
			var info core.ProviderInfo
			if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || info.Route == nil || info.Route.Path != tc.want {
				t.Fatalf("connect: %d %s", w.Code, w.Body)
			}
			fs, ok := m.Get(p.ID)
			if !ok {
				t.Fatal("missing provider")
			}
			if _, err := fs.List("/"); err != nil {
				t.Fatal(err)
			}
			file := "/" + p.ID + ".bin"
			payload := bytes.Repeat([]byte("floe-frp"), 131072)
			if err := fs.WriteFileAtomic(file, payload); err != nil {
				t.Fatal(err)
			}
			if data, err := fs.ReadFile(file, int64(len(payload)+1)); err != nil || !bytes.Equal(data, payload) {
				t.Fatal("file round trip failed", err)
			}
			if err := fs.Remove(file); err != nil {
				t.Fatal(err)
			}
			target, _ := m.Target(p.ID)
			req, err := store.Request(p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if check, err := m.TestConnection(req); err != nil || check.Route == nil || check.Route.Path != tc.want {
				t.Fatal("probe failed", err)
			}
			if current, _ := m.Get(p.ID); current != fs {
				t.Fatal("test replaced active provider")
			}
			if req.Fingerprint != fp {
				t.Fatal("fingerprint missing")
			}
			req.Fingerprint = "SHA256:wrong"
			if _, err := m.TestConnection(req); !errors.As(err, new(*core.HostKeyChangedError)) {
				t.Fatal("unexpected key accepted", err)
			}
			args, err := s.tunnelSSHArgs(core.ConnectRequest{ID: p.ID}, target)
			if err != nil {
				t.Fatal(err)
			}
			if bin, err := exec.LookPath("ssh"); err == nil && tc.mode == "stcp" {
				// A noninteractive probe without a password must reach authentication,
				// not fail at host-key verification or prompt for a new localhost key.
				opts := []string{"-F", "none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", "-o", "PreferredAuthentications=none"}
				out, err := exec.CommandContext(t.Context(), bin, append(opts, args...)...).CombinedOutput()
				if err == nil || !bytes.Contains(out, []byte("Permission denied")) {
					t.Fatalf("OpenSSH pin: %v %s", err, out)
				}
			}
			cli, err := ssh.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", target.Port), &ssh.ClientConfig{User: "tester", Auth: []ssh.AuthMethod{ssh.Password("fixture-password")}, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
				if ssh.FingerprintSHA256(key) != fp {
					return errors.New("wrong key")
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			if len(m.ReapTunnels(time.Now().Add(time.Minute), map[string]bool{p.ID: true})) != 0 {
				t.Fatal("active transfer reaped")
			}
			if len(m.ReapTunnels(time.Now().Add(time.Minute), nil)) != 1 {
				t.Fatal("idle FRP session not reaped")
			}
			if _, _, err := cli.SendRequest("ping", true, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.ensureTransferProvider(p.ID, "源"); err != nil {
				t.Fatal(err)
			}
			restored, ok := m.Target(p.ID)
			if !ok || restored.Port != target.Port || restored.Route.Path != tc.want {
				t.Fatal("resume did not reuse visitor")
			}
			m.Remove(p.ID)
		})
	}
}
