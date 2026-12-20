package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"floe/internal/core"
	"floe/internal/tunnel"
)

func (s *sessionStore) nodePath() string {
	return filepath.Join(filepath.Dir(s.path), "frp_nodes.json")
}

func (s *sessionStore) loadNodes() error {
	s.nodes = make(map[string]tunnel.Node)
	data, err := os.ReadFile(s.nodePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &s.nodes); err != nil {
		return err
	}
	if s.nodes == nil {
		return errors.New("FRP 节点文件格式无效")
	}
	return nil
}

func (s *sessionStore) nodeInfo(n tunnel.Node) tunnel.NodeInfo {
	info := tunnel.NodeInfo{HasToken: n.Token != ""}
	n.Token = ""
	info.Node = n
	for _, item := range s.items {
		if item.FRP != nil && item.FRP.NodeID == n.ID {
			info.References++
		}
	}
	return info
}

func (s *sessionStore) listNodes() []tunnel.NodeInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := make([]tunnel.NodeInfo, 0, len(s.nodes))
	for _, n := range s.nodes {
		list = append(list, s.nodeInfo(n))
	}
	slices.SortFunc(list, func(a, b tunnel.NodeInfo) int { return strings.Compare(a.Name, b.Name) })
	return list
}

func (s *sessionStore) prepareNode(n tunnel.Node) (tunnel.Node, error) {
	if err := n.Validate(); err != nil {
		return n, err
	}
	if n.ID == "" {
		n.ID = "frp-" + randomToken(10)
	} else if old, ok := s.nodes[n.ID]; !ok {
		return n, errors.New("节点不存在")
	} else if n.Token == "" {
		var err error
		n.Token, err = s.decrypt(old.Token)
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func (s *sessionStore) changeNode(n tunnel.Node, remove bool) (tunnel.NodeInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var info tunnel.NodeInfo
	next := maps.Clone(s.nodes)
	if remove {
		old, ok := next[n.ID]
		if !ok {
			return info, errors.New("节点不存在")
		}
		if s.nodeInfo(old).References > 0 {
			return info, errors.New("请先解除该节点的会话关联")
		}
		delete(next, n.ID)
	} else {
		var err error
		n, err = s.prepareNode(n)
		if err != nil {
			return info, err
		}
		for _, other := range next {
			if other.ID != n.ID && strings.EqualFold(n.Name, other.Name) {
				return info, errors.New("节点名称已存在")
			}
		}
		if n.Token != "" {
			n.Token, err = s.encrypt(n.Token)
			if err != nil {
				return info, err
			}
		}
		next[n.ID] = n
		info = s.nodeInfo(n)
	}
	if err := persistJSON(s.nodePath(), next); err != nil {
		return info, err
	}
	s.nodes = next
	return info, nil
}

func safeFRP(c *tunnel.Config) *tunnel.Config {
	if c == nil {
		return nil
	}
	copy := *c
	copy.XKey = ""
	copy.SKey = ""
	return &copy
}

func sameTarget(a, b *tunnel.Config) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.NodeID == b.NodeID && a.ServerUser == b.ServerUser && a.XName == b.XName && a.SName == b.SName
}

func (s *sessionStore) encodeFRP(c tunnel.Config, old *tunnel.Config) (*tunnel.Config, error) {
	if _, ok := s.nodes[c.NodeID]; !ok {
		return nil, errors.New("请选择 FRP 节点")
	}
	var previousX, previousS string
	if old != nil {
		previousX, previousS = old.XKey, old.SKey
		if old.Shared {
			previousS = previousX
		}
	}
	retain := func(value, previous string) (string, error) {
		if value == "" {
			return previous, nil
		}
		return s.encrypt(value)
	}
	var err error
	if c.XKey, err = retain(c.XKey, previousX); err != nil {
		return nil, err
	}
	if c.SKey, err = retain(c.SKey, previousS); err != nil {
		return nil, err
	}
	if err := c.Normalize(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *sessionStore) decodeFRP(c *tunnel.Config) (*tunnel.Config, tunnel.Node, error) {
	if c == nil {
		return nil, tunnel.Node{}, nil
	}
	n, ok := s.nodes[c.NodeID]
	if !ok {
		return nil, n, errors.New("FRP 节点不存在")
	}
	cfg := *c
	for _, secret := range []*string{&n.Token, &cfg.XKey, &cfg.SKey} {
		value, err := s.decrypt(*secret)
		if err != nil {
			return nil, n, err
		}
		*secret = value
	}
	return &cfg, n, nil
}

func (s *Server) frpNodes(w http.ResponseWriter, r *http.Request) {
	store := s.sessionStore
	if r.Method == http.MethodGet {
		writeJSON(w, 200, store.listNodes())
		return
	}
	var node tunnel.Node
	var info tunnel.NodeInfo
	var err error
	if r.Method == http.MethodDelete {
		node.ID = strings.TrimPrefix(r.URL.Path, "/api/v1/frp/nodes/")
	} else if !decodeJSON(w, r, &node) {
		return
	}
	if r.URL.Path == "/api/v1/frp/nodes/test" {
		store.mu.RLock()
		node, err = store.prepareNode(node)
		store.mu.RUnlock()
		if err == nil {
			err = tunnel.TestNode(r.Context(), node)
		}
	} else {
		info, err = store.changeNode(node, r.Method == http.MethodDelete)
	}
	if err != nil {
		writeError(w, 400, "FRP_NODE_FAILED", "FRP 节点操作失败", err.Error())
		return
	}
	writeJSON(w, 200, info)
}

// Validate an unsaved form against a snapshot, including retained secrets.
// A test never replaces a session or trusts a new host key on disk.
func (s *Server) testConnection(w http.ResponseWriter, r *http.Request) {
	var input struct {
		core.ConnectRequest
		Key []byte `json:"test_key,omitempty"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	form := input.ConnectRequest
	defer clear(input.Key)
	if len(input.Key) > 2<<20 {
		writeError(w, 400, "KEY_TOO_LARGE", "SSH 私钥文件不能超过 2 MB", "")
		return
	}
	store := s.sessionStore
	store.mu.RLock()
	trial := &sessionStore{preview: true, key: store.key, nodes: store.nodes, items: make(map[string]savedSession)}
	if old, ok := store.items[form.ID]; ok {
		trial.items[form.ID] = old
	}
	store.mu.RUnlock()
	info, err := trial.Save(form)
	if err != nil {
		writeError(w, 400, "INVALID_SESSION", "请检查会话配置", err.Error())
		return
	}
	req, err := trial.Request(info.ID)
	if err == nil {
		if req.Fingerprint == "" {
			req.Fingerprint = form.Fingerprint
		}
		req.TestKey = input.Key
		info, err = s.manager.TestConnection(req)
	}
	if err != nil {
		if conflict, ok := hostKeyConflict(err); ok {
			writeJSON(w, 409, conflict)
			return
		}
		writeError(w, 502, "TEST_FAILED", "连接测试失败", err.Error())
		return
	}
	writeJSON(w, 200, info)
}

func (s *Server) monitorTunnels(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			for _, name := range s.manager.ReapTunnels(now.Add(-2*time.Minute), s.transfers.ActiveProviders()) {
				s.activity.Add("info", "FRP", "已释放空闲会话", name)
			}
		}
	}
}
