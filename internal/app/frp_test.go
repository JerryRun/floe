package app

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"floe/internal/core"
	"floe/internal/tunnel"
)

func TestFRPSessionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := newSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{sessionStore: store, manager: core.NewManager(), activity: newActivityLog(dir)}
	defer s.manager.Close()
	sensitive := []string{"test-node-token", "test-xtcp-secret", "test-stcp-secret", "test-ssh-password"}
	verify := func(data []byte) {
		t.Helper()
		for _, secret := range sensitive {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("credential returned or persisted in plaintext")
			}
		}
	}
	call := func(method, path string, body any, status int, out any) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		s.api(w, httptest.NewRequest(method, "/api/v1/"+path, bytes.NewReader(data)))
		verify(w.Body.Bytes())
		if w.Code != status {
			t.Fatal(path, w.Code, w.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var node tunnel.NodeInfo
	call("POST", "frp/nodes", tunnel.Node{Name: "lab", Host: "frp.example.com", Port: 7000, Token: sensitive[0], TLS: true}, 200, &node)
	if !node.HasToken || node.Token != "" {
		t.Fatal("token not redacted")
	}
	node.Name = "staging"
	call("POST", "frp/nodes", node.Node, 200, &node)
	f := tunnel.Config{NodeID: node.ID, Mode: "auto", XName: "dev-x", SName: "dev-s", XKey: sensitive[1], SKey: sensitive[2]}
	req := core.ConnectRequest{User: "dev", Password: sensitive[3], FRP: &f}
	var p core.ProviderInfo
	call("POST", "sessions", req, 201, &p)
	if p.Host != "" || p.FRPMode != "auto" {
		t.Fatal(p)
	}
	var details sessionDetails
	call("GET", "sessions/"+p.ID, nil, 200, &details)
	if details.FRP == nil || details.FRP.TimeoutMS != 3000 || details.FRP.Protocol != "quic" || details.FRP.XKey != "" || details.FRP.SKey != "" {
		t.Fatal("bad FRP details")
	}
	if err := store.TrustFingerprint(p.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	req.ID = p.ID
	req.Password = ""
	req.FRP = details.FRP
	req.FRP.Port = 41000
	call("POST", "sessions", req, 201, &p)
	var copy core.ProviderInfo
	call("POST", "sessions/"+p.ID+"/copy", nil, 201, &copy)
	var nodes []tunnel.NodeInfo
	call("GET", "frp/nodes", nil, 200, &nodes)
	if len(nodes) != 1 || nodes[0].References != 2 {
		t.Fatal(nodes)
	}
	call("DELETE", "frp/nodes/"+node.ID, nil, 400, nil)
	for _, file := range []string{"frp_nodes.json", "sessions.json", "activity.json"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		verify(data)
	}
	reloaded, err := newSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{p.ID, copy.ID} {
		r, err := reloaded.Request(id)
		if err != nil || r.Node.Token != sensitive[0] || r.FRP.XKey != sensitive[1] || r.FRP.SKey != sensitive[2] || r.Password != sensitive[3] || r.Fingerprint != "verified" {
			t.Fatal("credential or host key was lost", err)
		}
	}
	req.FRP.SName = "new-backup"
	req.Fingerprint = "verified"
	call("POST", "sessions", req, 201, &p)
	r, err := store.Request(p.ID)
	if err != nil || r.Fingerprint != "" {
		t.Fatal("retargeted backup kept trust")
	}
	req.Protocol = "ftp"
	call("POST", "sessions", req, 400, nil)
	req.Protocol = "sftp"
	req.FRP.NodeID = "missing"
	call("POST", "sessions", req, 400, nil)
	for _, id := range []string{p.ID, copy.ID} {
		call("DELETE", "sessions/"+id, nil, 200, nil)
	}
	call("DELETE", "frp/nodes/"+node.ID, nil, 200, nil)
}

func TestConnectionProbeIsTransient(t *testing.T) {
	dir := t.TempDir()
	store, err := newSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	port, fp := localSSH(t)
	s := &Server{sessionStore: store, manager: core.NewManager()}
	defer s.manager.Close()
	form := core.ConnectRequest{Host: "127.0.0.1", Port: port, User: "fixture", Password: "fixture-password"}
	probe := func(status int, contains string) {
		t.Helper()
		data, _ := json.Marshal(form)
		w := httptest.NewRecorder()
		s.api(w, httptest.NewRequest("POST", "/api/v1/sessions/test", bytes.NewReader(data)))
		if w.Code != status || !strings.Contains(w.Body.String(), contains) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	probe(409, "HOST_KEY_UNKNOWN")
	form.Fingerprint = fp
	probe(200, `"connected":true`)
	if len(store.List()) != 0 || len(s.manager.List()) != 0 {
		t.Fatal("test saved a provider")
	}
	if _, err := os.Stat(store.path); !os.IsNotExist(err) {
		t.Fatal("test modified session file")
	}
}

func TestTunnelTerminalPin(t *testing.T) {
	s := &Server{dataDir: filepath.Join(t.TempDir(), "with spaces")}
	req := core.ConnectRequest{ID: "test"}
	target := core.ConnectionTarget{Host: "127.0.0.1", Port: 56321, User: "dev", HostKey: "ssh-ed25519 fixture\n"}
	args, err := s.tunnelSSHArgs(req, target)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(args, " ")
	if !strings.Contains(line, "StrictHostKeyChecking=yes") || strings.Contains(line, "accept-new") || !strings.Contains(line, "-p 56321 dev@127.0.0.1") {
		t.Fatal(line)
	}
	files, _ := filepath.Glob(filepath.Join(s.dataDir, "terminal", "*.known_hosts"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || !strings.HasSuffix(string(data), " "+target.HostKey) {
		t.Fatal(err)
	}
	target.Port++
	second, err := s.tunnelSSHArgs(req, target)
	if err != nil || args[3] != second[3] {
		t.Fatal("pin changed on port change")
	}
}

func TestFRPIdleProtection(t *testing.T) {
	port, fp := localSSH(t)
	m := core.NewManager()
	defer m.Close()
	p, err := m.Connect(core.ConnectRequest{Host: "127.0.0.1", Port: port, User: "fixture", Password: "fixture-password", Fingerprint: fp})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ReapTunnels(time.Now().Add(time.Hour), nil)) != 0 {
		t.Fatal("direct connection reaped")
	}
	if _, ok := m.Get(p.ID); !ok {
		t.Fatal("direct session lost")
	}
}

func TestCLITransportUpdate(t *testing.T) {
	dir := t.TempDir()
	store, err := newSessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	node, err := store.changeNode(tunnel.Node{Name: "test", Host: "127.0.0.1", Port: 7000, TLS: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := tunnel.Config{NodeID: node.ID, Mode: "stcp", SName: "ssh", SKey: "cli-secret"}
	data, _ := json.Marshal(cfg)
	var out bytes.Buffer
	if err := cliSessionSave(store, "", []string{"--user", "dev", "--frp-stdin"}, bytes.NewReader(data), &out, &out); err != nil {
		t.Fatal(err)
	}
	id := store.List()[0].ID
	if err := cliSessionSave(store, id, []string{"--name", "office"}, nil, &out, &out); err != nil {
		t.Fatal(err)
	}
	if err := cliSessionShow(store, id, &out); err != nil {
		t.Fatal(err)
	}
	r, err := store.Request(id)
	if err != nil || r.FRP == nil || r.FRP.SKey != "cli-secret" || strings.Contains(out.String(), "cli-secret") {
		t.Fatal("CLI lost or printed credentials", err)
	}
	if err := cliSessionSave(store, id, []string{"--direct", "--host", "localhost"}, nil, &out, &out); err != nil {
		t.Fatal(err)
	}
	if r, err := store.Request(id); err != nil || r.FRP != nil {
		t.Fatal(err)
	}
}
