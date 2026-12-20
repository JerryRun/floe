package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"floe/internal/core"
)

//go:embed web/*
var webFiles embed.FS

type Server struct {
	dataDir         string
	manager         *core.Manager
	sessionStore    *sessionStore
	bookmarks       *bookmarkStore
	preferences     *Preferences
	memoryMu        sync.RWMutex
	memories        *memoryStore
	retiredMemories []*memoryStore
	templates       *transferTemplateStore
	transfers       *core.TransferEngine
	connectProvider func(core.ConnectRequest) (core.ProviderInfo, error)
	sessionLocks    [64]sync.Mutex
	activity        *activityLog
	askPassMu       sync.Mutex
	askPassTokens   map[string]askPassSecret
	listener        net.Listener
	httpServer      *http.Server
	origin          string
	monitorCancel   context.CancelFunc
	htmlPreviewMu   sync.Mutex
	htmlPreviews    map[string]htmlPreviewDocument
}

func New(dataDir string) (*Server, error) {
	preferences, _ := LoadPreferences(dataDir)
	return NewWithPreferences(dataDir, preferences)
}

func NewWithPreferences(dataDir string, preferences *Preferences) (*Server, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	if preferences == nil {
		var err error
		preferences, err = LoadPreferences(dataDir)
		if err != nil {
			return nil, err
		}
	}
	manager := core.NewManager()
	if err := createBaseProvider(manager, dataDir); err != nil {
		return nil, err
	}
	sessionStore, err := newSessionStore(dataDir)
	if err != nil {
		return nil, err
	}
	bookmarks, err := newBookmarkStore(dataDir)
	if err != nil {
		return nil, err
	}
	memoryDir, err := resolveKnowledgeBaseDir(dataDir, preferences.KnowledgeBaseDir())
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(memoryDir, 0o700); err != nil {
		return nil, err
	}
	memories, err := newMemoryStore(memoryDir)
	if err != nil {
		return nil, err
	}
	templates, err := newTransferTemplateStore(dataDir)
	if err != nil {
		return nil, err
	}
	server := &Server{
		dataDir: dataDir, manager: manager, sessionStore: sessionStore,
		bookmarks:       bookmarks,
		preferences:     preferences,
		memories:        memories,
		templates:       templates,
		transfers:       core.NewTransferEngine(manager, filepath.Join(dataDir, "tasks.json")),
		connectProvider: manager.Connect,
		activity:        newActivityLog(dataDir),
		askPassTokens:   make(map[string]askPassSecret),
		htmlPreviews:    make(map[string]htmlPreviewDocument),
	}
	server.activity.Add("info", "system", "Floe Core 已启动", "")
	return server, nil
}

func resolveKnowledgeBaseDir(dataDir, configured string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return filepath.Clean(dataDir), nil
	}
	if !filepath.IsAbs(configured) {
		return "", errors.New("知识库存储位置必须是绝对路径")
	}
	return filepath.Clean(configured), nil
}

func createBaseProvider(manager *core.Manager, dataDir string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		home = dataDir
	}
	local, err := core.NewLocalFSWithKind("local", "本地", home, "local", "本地")
	if err != nil {
		return err
	}
	manager.Add(local)
	return nil
}

func randomToken(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

func (s *Server) Start(address string) (string, <-chan error, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return "", nil, err
	}
	s.listener = listener
	origin, originErr := friendlyLoopbackOrigin(listener.Addr().String())
	if originErr != nil {
		_ = listener.Close()
		return "", nil, originErr
	}
	// Keep the server bound to the numeric loopback address, but show a more
	// readable URL in the browser and Windows Terminal AskPass flow.
	s.origin = origin
	mux := http.NewServeMux()
	mux.HandleFunc("GET /askpass/{token}", s.askPass)
	mux.HandleFunc("POST /askpass/{token}/revoke", s.revokeAskPassHTTP)
	mux.HandleFunc("/api/", s.api)
	mux.HandleFunc("/", s.static)
	s.httpServer = &http.Server{
		Handler: securityHeaders(s.requireLocalAccess(mux)), ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20,
	}
	done := make(chan error, 1)
	go func() { done <- s.httpServer.Serve(listener) }()
	monitorContext, cancelMonitor := context.WithCancel(context.Background())
	s.monitorCancel = cancelMonitor
	go s.monitorTransferActivity(monitorContext)
	go s.monitorTunnels(monitorContext)
	return s.origin + "/", done, nil
}

func friendlyLoopbackOrigin(listenerAddress string) (string, error) {
	_, port, err := net.SplitHostPort(listenerAddress)
	if err != nil {
		return "", err
	}
	return "http://localhost:" + port, nil
}

// LaunchURL returns the stable local application URL.
func (s *Server) LaunchURL() string {
	return s.origin + "/"
}

func (s *Server) Shutdown(ctx context.Context) error {
	if s.monitorCancel != nil {
		s.monitorCancel()
	}
	var shutdownErr error
	if s.httpServer != nil {
		shutdownErr = s.httpServer.Shutdown(ctx)
	}
	_ = s.manager.Close()
	s.memoryMu.Lock()
	stores := append([]*memoryStore{s.memories}, s.retiredMemories...)
	s.retiredMemories = nil
	s.memoryMu.Unlock()
	for _, store := range stores {
		if store != nil {
			_ = store.Close()
		}
	}
	return shutdownErr
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; font-src 'self' data: blob:; media-src 'self' blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireLocalAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isLocalHost(r.Host) {
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
				http.Error(w, "invalid origin", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isLocalHost(requestHost string) bool {
	host, port, err := net.SplitHostPort(requestHost)
	if err != nil {
		return false
	}
	_, expectedPort, err := net.SplitHostPort(strings.TrimPrefix(s.origin, "http://"))
	if err != nil || port != expectedPort {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	file := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if file == "" || file == "." {
		file = "index.html"
	}
	data, err := webFiles.ReadFile("web/" + file)
	if err != nil {
		data, err = webFiles.ReadFile("web/index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		file = "index.html"
	}
	if contentType := mime.TypeByExtension(path.Ext(file)); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
		// Kept for compatibility with pages loaded from pre-v0.2.3 builds.
		writeJSON(w, http.StatusOK, map[string]string{"csrf": "", "name": "Floe"})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/providers":
		writeJSON(w, http.StatusOK, s.providers())
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tools/jq":
		s.runJQ(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bookmarks":
		writeJSON(w, http.StatusOK, s.bookmarks.List())
	case r.Method == http.MethodPut && r.URL.Path == "/api/v1/bookmarks":
		s.saveBookmarks(w, r)
	case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/bookmarks":
		s.updateBookmark(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memory-settings":
		s.memorySettings(w)
	case r.Method == http.MethodPut && r.URL.Path == "/api/v1/memory-settings":
		s.saveMemorySettings(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memory-search-history":
		s.listMemorySearchHistory(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/memory-search-history":
		s.recordMemorySearchHistory(w, r)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/memory-search-history":
		s.deleteMemorySearchHistory(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memory-stream":
		s.memoryStream(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memories":
		s.listMemories(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/memories":
		s.saveMemory(w, r, "")
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/memories/") && strings.HasSuffix(r.URL.Path, "/used"):
		s.markMemoryUsed(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/memories/"):
		s.memoryDetails(w, r)
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v1/memories/"):
		s.saveMemory(w, r, strings.TrimPrefix(r.URL.Path, "/api/v1/memories/"))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/memories/"):
		s.deleteMemory(w, r)
	case (r.Method == http.MethodGet || r.Method == http.MethodPost) && r.URL.Path == "/api/v1/frp/nodes",
		r.Method == http.MethodPost && r.URL.Path == "/api/v1/frp/nodes/test",
		r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/frp/nodes/"):
		s.frpNodes(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/frp/active":
		var ids []string
		if !decodeJSON(w, r, &ids) {
			return
		}
		for _, id := range ids {
			s.manager.Get(id)
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/sessions/test":
		s.testConnection(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/sessions":
		s.saveSession(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/sessions/private-key":
		s.uploadPrivateKey(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/sessions/") && strings.HasSuffix(r.URL.Path, "/copy"):
		s.copySession(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/sessions/"):
		s.sessionDetails(w, r)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/sessions/"):
		s.deleteSession(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/connections/"):
		s.connectSaved(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/files":
		s.listFiles(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/files/thumbnail":
		s.thumbnail(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/files/raw":
		s.rawFile(w, r)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/api/v1/files/media":
		s.mediaFile(w, r)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/api/v1/files/pdf":
		s.pdfFile(w, r)
	case r.URL.Path == "/api/v1/files/content" && r.Method == http.MethodGet:
		s.readContent(w, r)
	case r.URL.Path == "/api/v1/files/content" && r.Method == http.MethodPut:
		s.writeContent(w, r)
	case r.URL.Path == "/api/v1/files/html-preview" && r.Method == http.MethodPost:
		s.createHTMLPreview(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/files/html-preview/") && r.Method == http.MethodGet:
		s.serveHTMLPreview(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/files/html-preview/") && r.Method == http.MethodDelete:
		s.deleteHTMLPreview(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/files/html-resource/") && r.Method == http.MethodGet:
		s.serveHTMLPreviewResource(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/files/resolve-links":
		s.resolveLinks(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/files/mkdir":
		s.mkdir(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/files/create":
		s.createFile(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/files/rename":
		s.renameFile(w, r)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/files":
		s.deleteFile(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/local/directories":
		writeJSON(w, http.StatusOK, localDirectories())
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/local/tree":
		s.localTree(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/local/tabs":
		s.createLocalTab(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/transfers":
		s.createTransfer(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/transfer-templates":
		writeJSON(w, http.StatusOK, s.templates.List())
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/transfer-templates":
		s.saveTransferTemplate(w, r)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/transfer-templates/"):
		s.deleteTransferTemplate(w, r)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/run") && strings.HasPrefix(r.URL.Path, "/api/v1/transfer-templates/"):
		s.runTransferTemplate(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/transfers":
		s.listTransfers(w)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/transfers":
		s.clearTransfers(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/transfers/"):
		s.transferAction(w, r)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/transfers/"):
		s.deleteTransfer(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/events":
		s.events(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/logs":
		writeJSON(w, http.StatusOK, s.activity.List(500))
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/logs":
		s.addClientLog(w, r)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/logs":
		writeJSON(w, http.StatusOK, map[string]int{"removed": s.activity.Clear()})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/terminal/tabs":
		s.openTerminal(w, r)
	default:
		writeError(w, http.StatusNotFound, "API_NOT_FOUND", "API endpoint not found", "")
	}
}

func (s *Server) saveBookmarks(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Key     string         `json:"key"`
		Entries []PathBookmark `json:"entries"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if err := s.bookmarks.Save(request.Key, request.Entries); err != nil {
		writeError(w, http.StatusBadRequest, "BOOKMARK_SAVE_FAILED", "保存书签失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) updateBookmark(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Key    string       `json:"key"`
		Entry  PathBookmark `json:"entry"`
		Remove bool         `json:"remove"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	entries, err := s.bookmarks.Update(request.Key, request.Entry, request.Remove)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BOOKMARK_SAVE_FAILED", "保存书签失败", err.Error())
		return
	}
	if entries == nil {
		entries = []PathBookmark{}
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) listMemories(w http.ResponseWriter, r *http.Request) {
	limit := 80
	if value := strings.TrimSpace(r.URL.Query().Get("limit")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			limit = parsed
		}
	}
	items, err := s.memoryStore().List(r.URL.Query().Get("q"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "MEMORY_LIST_FAILED", "无法读取速查记录", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) listMemorySearchHistory(w http.ResponseWriter, r *http.Request) {
	items, err := s.memoryStore().ListSearchHistory(r.URL.Query().Get("q"), maxMemorySearchHistory)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "MEMORY_SEARCH_HISTORY_LIST_FAILED", "无法读取搜索历史", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) recordMemorySearchHistory(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Query string `json:"query"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	item, err := s.memoryStore().RecordSearchHistory(request.Query)
	if err != nil {
		writeError(w, http.StatusBadRequest, "MEMORY_SEARCH_HISTORY_SAVE_FAILED", "保存搜索历史失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) deleteMemorySearchHistory(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("query")
	if err := s.memoryStore().DeleteSearchHistory(query); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "MEMORY_SEARCH_HISTORY_NOT_FOUND", "搜索历史不存在", "")
			return
		}
		writeError(w, http.StatusBadRequest, "MEMORY_SEARCH_HISTORY_DELETE_FAILED", "删除搜索历史失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) memoryStream(w http.ResponseWriter, r *http.Request) {
	limit := 60
	if value := strings.TrimSpace(r.URL.Query().Get("limit")); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			limit = parsed
		}
	}
	page, err := s.memoryStore().Stream(
		strings.TrimSpace(r.URL.Query().Get("anchor")),
		strings.TrimSpace(r.URL.Query().Get("before")),
		strings.TrimSpace(r.URL.Query().Get("after")),
		limit,
	)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "MEMORY_BLOCK_NOT_FOUND", "知识内容位置不存在", "")
			return
		}
		writeError(w, http.StatusInternalServerError, "MEMORY_STREAM_FAILED", "无法读取知识上下文", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) memoryDetails(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/memories/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "MEMORY_NOT_FOUND", "速查内容不存在", "")
		return
	}
	item, err := s.memoryStore().Get(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "MEMORY_NOT_FOUND", "速查内容不存在", "")
			return
		}
		writeError(w, http.StatusInternalServerError, "MEMORY_READ_FAILED", "无法读取速查内容", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) saveMemory(w http.ResponseWriter, r *http.Request, id string) {
	if strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "MEMORY_NOT_FOUND", "速查记录不存在", "")
		return
	}
	var request struct {
		Content    string `json:"content"`
		Source     string `json:"source"`
		SourcePath string `json:"source_path"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	item, err := s.memoryStore().Save(id, request.Content, request.Source, request.SourcePath)
	if err != nil {
		writeError(w, http.StatusBadRequest, "MEMORY_SAVE_FAILED", "保存速查记录失败", err.Error())
		return
	}
	status := http.StatusOK
	if id == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, item)
}

func (s *Server) deleteMemory(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/memories/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "MEMORY_NOT_FOUND", "速查记录不存在", "")
		return
	}
	if err := s.memoryStore().Delete(id); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "MEMORY_NOT_FOUND", "速查记录不存在", "")
			return
		}
		writeError(w, http.StatusInternalServerError, "MEMORY_DELETE_FAILED", "删除速查记录失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) markMemoryUsed(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/memories/"), "/used")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "MEMORY_NOT_FOUND", "速查记录不存在", "")
		return
	}
	if err := s.memoryStore().MarkUsed(id); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "MEMORY_NOT_FOUND", "速查记录不存在", "")
			return
		}
		writeError(w, http.StatusInternalServerError, "MEMORY_UPDATE_FAILED", "无法更新速查记录", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) memoryStore() *memoryStore {
	s.memoryMu.RLock()
	defer s.memoryMu.RUnlock()
	return s.memories
}

func (s *Server) memorySettings(w http.ResponseWriter) {
	store := s.memoryStore()
	writeJSON(w, http.StatusOK, map[string]any{
		"path": store.Directory(), "default_path": filepath.Clean(s.dataDir),
		"custom": !samePath(store.Directory(), s.dataDir), "count": store.Count(),
	})
}

func (s *Server) saveMemorySettings(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Path         string `json:"path"`
		CopyExisting bool   `json:"copy_existing"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	target, err := resolveKnowledgeBaseDir(s.dataDir, request.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "MEMORY_PATH_INVALID", "知识库存储位置无效", err.Error())
		return
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		writeError(w, http.StatusBadRequest, "MEMORY_PATH_INVALID", "无法创建知识库目录", err.Error())
		return
	}
	current := s.memoryStore()
	if samePath(current.Directory(), target) {
		s.memorySettings(w)
		return
	}
	if request.CopyExisting {
		if err := copyMemoryStoreFiles(current, target); err != nil {
			writeError(w, http.StatusConflict, "MEMORY_COPY_FAILED", "复制现有知识库失败", err.Error())
			return
		}
	}
	next, err := newMemoryStore(target)
	if err != nil {
		writeError(w, http.StatusBadRequest, "MEMORY_PATH_INVALID", "无法打开目标知识库", err.Error())
		return
	}
	storedPath := target
	if samePath(target, s.dataDir) {
		storedPath = ""
	}
	if err := s.preferences.SetKnowledgeBaseDir(storedPath); err != nil {
		_ = next.Close()
		writeError(w, http.StatusInternalServerError, "MEMORY_SETTINGS_SAVE_FAILED", "无法保存知识库位置", err.Error())
		return
	}
	s.memoryMu.Lock()
	s.memories = next
	s.retiredMemories = append(s.retiredMemories, current)
	s.memoryMu.Unlock()
	s.memorySettings(w)
}

func samePath(left, right string) bool {
	left = filepath.Clean(left)
	right = filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func copyMemoryStoreFiles(source *memoryStore, targetDir string) error {
	targetData := filepath.Join(targetDir, "memories.db")
	for _, target := range []string{
		targetData,
		filepath.Join(targetDir, "memories.json"),
		filepath.Join(targetDir, "memory.key"),
	} {
		if _, err := os.Stat(target); err == nil {
			return errors.New("目标目录已经包含知识库；取消“复制现有记录”可直接切换")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	source.mu.Lock()
	defer source.mu.Unlock()
	if _, err := source.db.Exec(`VACUUM INTO ?`, targetData); err != nil {
		_ = os.Remove(targetData)
		return err
	}
	return os.Chmod(targetData, 0o600)
}

func (s *Server) addClientLog(w http.ResponseWriter, r *http.Request) {
	var entry struct{ Level, Category, Message, Detail string }
	if !decodeJSON(w, r, &entry) {
		return
	}
	if entry.Level != "info" && entry.Level != "warning" && entry.Level != "error" {
		entry.Level = "error"
	}
	entry.Category = strings.TrimSpace(entry.Category)
	entry.Message = strings.TrimSpace(entry.Message)
	if entry.Category == "" {
		entry.Category = "browser"
	}
	if entry.Message == "" {
		writeError(w, http.StatusBadRequest, "LOG_INVALID", "日志内容不能为空", "")
		return
	}
	entry.Category = truncateText(entry.Category, 40)
	entry.Message = truncateText(entry.Message, 240)
	entry.Detail = truncateText(entry.Detail, 2000)
	s.activity.Add(entry.Level, entry.Category, entry.Message, entry.Detail)
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func truncateText(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func (s *Server) providers() []core.ProviderInfo {
	connected := s.manager.List()
	connectedIDs := make(map[string]bool, len(connected))
	for _, provider := range connected {
		connectedIDs[provider.ID] = true
	}
	for _, saved := range s.sessionStore.List() {
		if index := slices.IndexFunc(connected, func(item core.ProviderInfo) bool { return item.ID == saved.ID }); index >= 0 {
			// The live provider intentionally exposes only its safe runtime
			// identity. Merge the saved, non-secret connection fields so the
			// client can show a useful tooltip without another request.
			connected[index].FRPMode = saved.FRPMode
			connected[index].Host = saved.Host
			connected[index].Port = saved.Port
			connected[index].User = saved.User
			connected[index].AuthMethod = saved.AuthMethod
			continue
		}
		if !connectedIDs[saved.ID] {
			connected = append(connected, saved)
		}
	}
	return connected
}

// Serialize edits, interactive connections and transfer recovery for the same
// session without holding the store lock across an FRP/SSH handshake.
var sessionLockSeed = maphash.MakeSeed()

func (s *Server) lockSession(id string) func() {
	mu := &s.sessionLocks[maphash.String(sessionLockSeed, id)%uint64(len(s.sessionLocks))]
	mu.Lock()
	return mu.Unlock
}

func (s *Server) saveSession(w http.ResponseWriter, r *http.Request) {
	var req core.ConnectRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	defer s.lockSession(req.ID)()
	provider, err := s.sessionStore.Save(req)
	if err != nil {
		s.activity.Add("error", "session", "保存会话失败", err.Error())
		writeError(w, http.StatusBadRequest, "SESSION_SAVE_FAILED", "保存会话失败", err.Error())
		return
	}
	if req.ID != "" {
		s.manager.Remove(req.ID)
	}
	s.activity.Add("info", "session", "已保存会话 "+provider.Name, provider.Location)
	writeJSON(w, http.StatusCreated, provider)
}

func (s *Server) uploadPrivateKey(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "PRIVATE_KEY_READ_FAILED", "无法读取 SSH 私钥文件", err.Error())
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "PRIVATE_KEY_EMPTY", "SSH 私钥文件不能为空", "")
		return
	}
	if !strings.Contains(string(data), "PRIVATE KEY") {
		writeError(w, http.StatusBadRequest, "PRIVATE_KEY_INVALID", "请选择 OpenSSH 或 PEM 格式的私钥文件", "公钥认证需要客户端私钥，不能选择 .pub 公钥文件")
		return
	}
	directory := filepath.Join(s.dataDir, "keys")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "PRIVATE_KEY_SAVE_FAILED", "无法保存 SSH 私钥文件", err.Error())
		return
	}
	keyPath := filepath.Join(directory, "identity-"+randomToken(16))
	if err := os.WriteFile(keyPath, data, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, "PRIVATE_KEY_SAVE_FAILED", "无法保存 SSH 私钥文件", err.Error())
		return
	}
	s.activity.Add("info", "session", "已导入 SSH 私钥文件", filepath.Base(keyPath))
	writeJSON(w, http.StatusCreated, map[string]string{"path": keyPath})
}

func sessionIDFromPath(value string) (string, bool) {
	id := strings.TrimPrefix(value, "/api/v1/sessions/")
	return id, id != "" && !strings.Contains(id, "/")
}

func sessionCopyIDFromPath(value string) (string, bool) {
	value = strings.TrimPrefix(value, "/api/v1/sessions/")
	id := strings.TrimSuffix(value, "/copy")
	return id, id != "" && id != value && !strings.Contains(id, "/")
}

func (s *Server) copySession(w http.ResponseWriter, r *http.Request) {
	id, valid := sessionCopyIDFromPath(r.URL.Path)
	if !valid {
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "会话不存在", "")
		return
	}
	provider, err := s.sessionStore.Copy(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SESSION_COPY_FAILED", "复制会话失败", err.Error())
		return
	}
	s.activity.Add("info", "session", "已复制会话 "+provider.Name, provider.Location)
	writeJSON(w, http.StatusCreated, provider)
}

func (s *Server) sessionDetails(w http.ResponseWriter, r *http.Request) {
	id, valid := sessionIDFromPath(r.URL.Path)
	if !valid {
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "会话不存在", "")
		return
	}
	details, err := s.sessionStore.Details(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "会话不存在", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, details)
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	id, valid := sessionIDFromPath(r.URL.Path)
	if !valid {
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "会话不存在", "")
		return
	}
	defer s.lockSession(id)()
	details, err := s.sessionStore.Details(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "会话不存在", err.Error())
		return
	}
	if err := s.sessionStore.Delete(id); err != nil {
		writeError(w, http.StatusBadRequest, "SESSION_DELETE_FAILED", "删除会话失败", err.Error())
		return
	}
	s.manager.Remove(id)
	s.activity.Add("info", "session", "已删除会话 "+details.Name, details.Host)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) connectSaved(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/connections/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "会话不存在", "")
		return
	}
	defer s.lockSession(id)()
	if provider, ok := s.manager.Get(id); ok {
		target, _ := s.manager.Target(id)
		writeJSON(w, http.StatusOK, core.ProviderInfo{Route: target.Route,
			ID: provider.ID(), Name: provider.Name(), Kind: provider.Kind(), Group: provider.Group(),
			Location: provider.Location(), Connected: true,
		})
		return
	}
	var confirmation struct{ Fingerprint string }
	if !decodeJSON(w, r, &confirmation) {
		return
	}
	req, err := s.sessionStore.Request(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "SESSION_NOT_FOUND", "会话不存在", err.Error())
		return
	}
	if req.FRP != nil && req.Fingerprint != "" {
		confirmation.Fingerprint = ""
	}
	if confirmation.Fingerprint != "" {
		req.Fingerprint = confirmation.Fingerprint
	}
	if req.FRP != nil && confirmation.Fingerprint == "" {
		s.activity.Add("info", "FRP", "正在建立隧道 · "+req.Name, req.Node.Name+" · "+req.FRP.Mode)
	}
	provider, err := s.connectProvider(req)
	if err != nil {
		if conflict, ok := hostKeyConflict(err); ok {
			if conflict["code"] == "HOST_KEY_CHANGED" {
				s.activity.Add("warning", req.Protocol, "服务器主机密钥已变化 "+req.Name,
					fmt.Sprintf("旧指纹 %s · 新指纹 %s", conflict["expected"], conflict["received"]))
			}
			writeJSON(w, http.StatusConflict, conflict)
			return
		}
		s.activity.Add("error", req.Protocol, "连接失败 "+req.Name, fmt.Sprintf("%s:%d · %v", req.Host, req.Port, err))
		writeError(w, http.StatusBadGateway, "CONNECT_FAILED", strings.ToUpper(req.Protocol)+" 连接失败", err.Error())
		return
	}
	if confirmation.Fingerprint != "" {
		if err := s.sessionStore.TrustFingerprint(id, confirmation.Fingerprint); err != nil {
			s.manager.Remove(id)
			writeError(w, 500, "TRUST_FAILED", "无法保存服务器主机指纹", err.Error())
			return
		}
	}
	if route := provider.Route; route != nil {
		if route.Mode == "auto" && route.Path == "stcp" {
			s.activity.Add("warning", "FRP", "P2P 未建立，已改用 STCP 中转", req.Name)
		}
		s.activity.Add("info", "FRP", route.Label()+"已就绪", route.Node+" · "+route.Proxy)
	}
	endpoint := fmt.Sprintf("%s:%d", req.Host, req.Port)
	if provider.Route != nil {
		endpoint = provider.Route.Node + " · " + provider.Route.Proxy
	}
	s.activity.Add("info", req.Protocol, "连接成功 "+req.Name, endpoint)
	writeJSON(w, http.StatusCreated, provider)
}

func hostKeyConflict(err error) (map[string]any, bool) {
	var changed *core.HostKeyChangedError
	if errors.As(err, &changed) {
		return map[string]any{
			"code": "HOST_KEY_CHANGED", "message": "服务器主机密钥已变化",
			"expected": changed.Expected, "received": changed.Received,
		}, true
	}
	var unknown *core.UnknownHostKeyError
	if errors.As(err, &unknown) {
		return map[string]any{
			"code": "HOST_KEY_UNKNOWN", "message": "请核对服务器主机指纹", "fingerprint": unknown.Fingerprint,
		}, true
	}
	return nil, false
}

func (s *Server) provider(w http.ResponseWriter, id string) (core.FileSystem, bool) {
	provider, ok := s.manager.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "PROVIDER_NOT_FOUND", "连接不存在或已经断开", "")
		return nil, false
	}
	return provider, true
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	provider, ok := s.provider(w, r.URL.Query().Get("provider"))
	if !ok {
		return
	}
	remotePath := r.URL.Query().Get("path")
	if remotePath == "" {
		remotePath = "/"
	}
	entries, err := provider.List(remotePath)
	if err != nil {
		s.activity.Add("error", provider.Kind(), "读取目录失败", fmt.Sprintf("%s %s · %v", provider.Name(), remotePath, err))
		if provider.Kind() != "local" && core.IsConnectionError(err) {
			s.manager.Remove(provider.ID())
			writeError(w, http.StatusBadGateway, "CONNECTION_LOST", "连接已断开，正在重新连接", err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "LIST_FAILED", "无法读取目录", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": remotePath, "display_path": provider.DisplayPath(remotePath), "entries": entries})
}

func (s *Server) rawFile(w http.ResponseWriter, r *http.Request) {
	provider, ok := s.provider(w, r.URL.Query().Get("provider"))
	if !ok {
		return
	}
	remotePath := r.URL.Query().Get("path")
	contentType := mime.TypeByExtension(strings.ToLower(path.Ext(remotePath)))
	if !strings.HasPrefix(contentType, "image/") {
		writeError(w, http.StatusUnsupportedMediaType, "IMAGE_UNSUPPORTED", "该文件不是浏览器支持的图片", "")
		return
	}
	info, err := provider.Stat(remotePath)
	if err != nil || info.IsDir {
		writeError(w, http.StatusBadRequest, "IMAGE_READ_FAILED", "无法读取图片", errorDetail(err))
		return
	}
	reader, err := provider.OpenRead(remotePath)
	if err != nil {
		writeError(w, http.StatusBadGateway, "IMAGE_READ_FAILED", "无法读取图片", err.Error())
		return
	}
	defer reader.Close()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeContent(w, r, path.Base(remotePath), info.Modified, io.NewSectionReader(reader, 0, info.Size))
}

func errorDetail(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// maxResolveLinkPaths bounds one on-demand resolve request. A listing only marks
// entries unresolved past its own budget, so the browser never needs more.
const maxResolveLinkPaths = 512

// resolveLinks reports what each named symlink points at. Listings resolve a
// bounded number of links inline and leave the rest to this endpoint, so a
// directory made almost entirely of links still renders immediately.
func (s *Server) resolveLinks(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string   `json:"provider"`
		Paths    []string `json:"paths"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	provider, ok := s.provider(w, req.Provider)
	if !ok {
		return
	}
	resolver, ok := provider.(core.LinkResolver)
	if !ok {
		writeError(w, http.StatusNotImplemented, "RESOLVE_UNSUPPORTED", "该连接不支持解析链接", provider.Kind())
		return
	}
	if len(req.Paths) > maxResolveLinkPaths {
		req.Paths = req.Paths[:maxResolveLinkPaths]
	}
	type resolved struct {
		Path   string `json:"path"`
		Target string `json:"link_target,omitempty"`
		IsDir  bool   `json:"is_dir"`
		Size   int64  `json:"size"`
		Broken bool   `json:"link_broken,omitempty"`
	}
	results := make([]resolved, 0, len(req.Paths))
	for _, remotePath := range req.Paths {
		if remotePath == "" {
			continue
		}
		target, info, err := resolver.ResolveLink(remotePath)
		if err != nil {
			if provider.Kind() != "local" && core.IsConnectionError(err) {
				s.manager.Remove(provider.ID())
				writeError(w, http.StatusBadGateway, "CONNECTION_LOST", "连接已断开，正在重新连接", err.Error())
				return
			}
			results = append(results, resolved{Path: remotePath, Target: target, Broken: true})
			continue
		}
		results = append(results, resolved{Path: remotePath, Target: target, IsDir: info.IsDir, Size: info.Size})
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": results})
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) {
	var req struct{ Provider, Path string }
	if !decodeJSON(w, r, &req) {
		return
	}
	provider, ok := s.provider(w, req.Provider)
	if !ok {
		return
	}
	if err := provider.Mkdir(req.Path); err != nil {
		writeError(w, http.StatusBadRequest, "MKDIR_FAILED", "新建目录失败", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func (s *Server) createFile(w http.ResponseWriter, r *http.Request) {
	var req struct{ Provider, Path string }
	if !decodeJSON(w, r, &req) {
		return
	}
	provider, ok := s.provider(w, req.Provider)
	if !ok {
		return
	}
	if _, err := provider.Stat(req.Path); err == nil {
		writeError(w, http.StatusConflict, "FILE_EXISTS", "文件已经存在", "")
		return
	}
	if err := provider.WriteFileAtomic(req.Path, nil); err != nil {
		writeError(w, http.StatusBadRequest, "CREATE_FAILED", "新建文件失败", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func (s *Server) renameFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Path     string `json:"path"`
		NewPath  string `json:"new_path"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Path) == "" || strings.TrimSpace(req.NewPath) == "" {
		writeError(w, http.StatusBadRequest, "RENAME_INVALID", "原路径和新路径不能为空", "")
		return
	}
	provider, ok := s.provider(w, req.Provider)
	if !ok {
		return
	}
	if _, err := provider.Stat(req.Path); err != nil {
		writeError(w, http.StatusBadRequest, "RENAME_SOURCE_MISSING", "原文件或目录不存在", err.Error())
		return
	}
	if _, err := provider.Stat(req.NewPath); err == nil {
		writeError(w, http.StatusConflict, "RENAME_TARGET_EXISTS", "目标名称已经存在", "")
	} else if !isNotFoundError(err) {
		writeError(w, http.StatusBadRequest, "RENAME_TARGET_CHECK_FAILED", "无法检查目标名称", err.Error())
		return
	}
	if err := provider.Rename(req.Path, req.NewPath); err != nil {
		writeError(w, http.StatusBadRequest, "RENAME_FAILED", "重命名失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": req.NewPath})
}

func isNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, fragment := range []string{"not found", "no such file", "no such file or directory", "remote path not found", "does not exist", "file does not exist"} {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	var req struct{ Provider, Path string }
	if !decodeJSON(w, r, &req) {
		return
	}
	provider, ok := s.provider(w, req.Provider)
	if !ok {
		return
	}
	if err := provider.Remove(req.Path); err != nil {
		writeError(w, http.StatusBadRequest, "DELETE_FAILED", "删除失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type localDirectory struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func localDirectories() []localDirectory {
	result := make([]localDirectory, 0, 12)
	seen := make(map[string]bool)
	add := func(name, value string) {
		if value == "" {
			return
		}
		clean := filepath.Clean(value)
		key := strings.ToLower(clean)
		if seen[key] {
			return
		}
		seen[key] = true
		result = append(result, localDirectory{Name: name, Path: clean})
	}
	for _, root := range logicalRoots() {
		add(root.Name, root.Path)
	}
	home, _ := os.UserHomeDir()
	for _, directory := range []localDirectory{
		{Name: "用户目录", Path: home},
		{Name: "桌面", Path: filepath.Join(home, "Desktop")},
		{Name: "下载", Path: filepath.Join(home, "Downloads")},
		{Name: "文档", Path: filepath.Join(home, "Documents")},
	} {
		if info, err := os.Stat(directory.Path); err == nil && info.IsDir() {
			add(directory.Name, directory.Path)
		}
	}
	return result
}

func (s *Server) localTree(w http.ResponseWriter, r *http.Request) {
	requested := r.URL.Query().Get("path")
	if requested == "" {
		writeJSON(w, http.StatusOK, logicalRoots())
		return
	}
	root, err := filepath.Abs(requested)
	if err != nil {
		writeError(w, http.StatusBadRequest, "LOCAL_PATH_INVALID", "本地路径无效", err.Error())
		return
	}
	items, err := os.ReadDir(root)
	if err != nil {
		writeError(w, http.StatusBadRequest, "LOCAL_TREE_FAILED", "无法读取本地目录", err.Error())
		return
	}
	result := make([]localDirectory, 0, len(items))
	for _, item := range items {
		if !item.IsDir() {
			continue
		}
		result = append(result, localDirectory{Name: item.Name(), Path: filepath.Join(root, item.Name())})
	}
	sort.Slice(result, func(i, j int) bool { return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name) })
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) createLocalTab(w http.ResponseWriter, r *http.Request) {
	var req struct{ Path string }
	if !decodeJSON(w, r, &req) {
		return
	}
	root, err := filepath.Abs(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "LOCAL_PATH_INVALID", "本地路径无效", err.Error())
		return
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "LOCAL_PATH_INVALID", "本地目录不存在", "")
		return
	}
	name := filepath.Base(root)
	if volume := filepath.VolumeName(root); filepath.Clean(root) == volume+string(filepath.Separator) {
		name = volume
	}
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = root
	}
	id := "local-" + randomToken(12)
	provider, err := core.NewLocalFSWithKind(id, name, root, "local", "本地")
	if err != nil {
		writeError(w, http.StatusBadRequest, "LOCAL_TAB_FAILED", "无法创建本地标签", err.Error())
		return
	}
	s.manager.Add(provider)
	writeJSON(w, http.StatusCreated, core.ProviderInfo{ID: id, Name: name, Kind: "local", Group: "本地", Location: root, Connected: true})
}

func (s *Server) readContent(w http.ResponseWriter, r *http.Request) {
	provider, ok := s.provider(w, r.URL.Query().Get("provider"))
	if !ok {
		return
	}
	data, err := provider.ReadFile(r.URL.Query().Get("path"), textPreviewLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, "PREVIEW_FAILED", "无法预览文件", err.Error())
		return
	}
	document, err := decodeTextDocument(data)
	if err != nil {
		writeError(w, http.StatusUnsupportedMediaType, "BINARY_FILE", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, document)
}

func (s *Server) writeContent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider, Path, Content, ETag string
		Encoding                      string `json:"encoding"`
		BOM                           bool   `json:"bom"`
		Newline                       string `json:"newline"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	provider, ok := s.provider(w, req.Provider)
	if !ok {
		return
	}
	current, err := provider.ReadFile(req.Path, textPreviewLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, "READ_FAILED", "保存前无法读取远程文件", err.Error())
		return
	}
	digest := sha256.Sum256(current)
	if req.ETag == "" || req.ETag != hex.EncodeToString(digest[:]) {
		writeError(w, http.StatusPreconditionFailed, "EDIT_CONFLICT", "远程文件已经改变，请重新加载", "")
		return
	}
	currentDocument, err := decodeTextDocument(current)
	if err != nil {
		writeError(w, http.StatusUnsupportedMediaType, "BINARY_FILE", err.Error(), "")
		return
	}
	if req.Encoding == "" {
		req.Encoding = currentDocument.Encoding
		req.BOM = currentDocument.BOM
	}
	if req.Newline == "" {
		req.Newline = currentDocument.Newline
	}
	encoded, err := encodeTextDocument(req.Content, req.Encoding, req.BOM, req.Newline)
	if err != nil {
		writeError(w, http.StatusBadRequest, "TEXT_FORMAT_INVALID", "无法按指定文本格式保存", err.Error())
		return
	}
	if err := provider.WriteFileAtomic(req.Path, encoded); err != nil {
		writeError(w, http.StatusBadGateway, "SAVE_FAILED", "保存远程文件失败", err.Error())
		return
	}
	document, _ := decodeTextDocument(encoded)
	writeJSON(w, http.StatusOK, document)
}

func (s *Server) createTransfer(w http.ResponseWriter, r *http.Request) {
	var req core.TransferRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	source, ok := s.provider(w, req.SourceProvider)
	if !ok {
		return
	}
	target, ok := s.provider(w, req.TargetProvider)
	if !ok {
		return
	}
	info, err := source.Stat(req.SourcePath)
	if err != nil {
		s.activity.Add("error", "transfer", "无法创建传输任务", err.Error())
		writeError(w, http.StatusBadRequest, "TRANSFER_FAILED", "无法读取源文件", err.Error())
		return
	}
	if info.IsDir {
		tasks := make([]core.TransferTask, 0)
		if err := s.enqueueDirectory(source, target, req, &tasks, 2000); err != nil {
			s.activity.Add("error", "transfer", "目录传输创建失败", err.Error())
			var conflict *core.TransferConflictError
			if errors.As(err, &conflict) {
				s.writeTransferConflict(w, source, target, conflict)
				return
			}
			writeError(w, http.StatusBadRequest, "TRANSFER_FAILED", "无法创建目录传输任务", err.Error())
			return
		}
		for i := range tasks {
			tasks[i].Blocks = nil
		}
		writeJSON(w, http.StatusCreated, map[string]any{"directory": true, "tasks": tasks})
		s.activity.Add("info", "transfer", "目录传输已加入队列", fmt.Sprintf("%s → %s · %d 个文件", req.SourcePath, req.TargetPath, len(tasks)))
		return
	}
	task, err := s.transfers.Create(req)
	if err != nil {
		s.activity.Add("error", "transfer", "传输任务创建失败", err.Error())
		var conflict *core.TransferConflictError
		if errors.As(err, &conflict) {
			s.writeTransferConflict(w, source, target, conflict)
			return
		}
		writeError(w, http.StatusBadRequest, "TRANSFER_FAILED", "无法创建传输任务", err.Error())
		return
	}
	task.Blocks = nil
	s.activity.Add("info", "transfer", "传输已加入队列", req.SourcePath+" → "+req.TargetPath+" · 临时文件 "+task.PartPath)
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) writeTransferConflict(w http.ResponseWriter, source, target core.FileSystem, conflict *core.TransferConflictError) {
	payload := map[string]any{
		"code": "TRANSFER_CONFLICT", "message": "目标已存在",
		"source_path": conflict.SourcePath, "target_path": conflict.TargetPath,
	}
	if info, err := source.Stat(conflict.SourcePath); err == nil {
		payload["source"] = map[string]any{"path": conflict.SourcePath, "name": filepath.Base(conflict.SourcePath), "size": info.Size, "modified": info.Modified}
	}
	if info, err := target.Stat(conflict.TargetPath); err == nil {
		payload["target"] = map[string]any{"path": conflict.TargetPath, "name": filepath.Base(conflict.TargetPath), "size": info.Size, "modified": info.Modified}
	}
	writeJSON(w, http.StatusConflict, payload)
}

func (s *Server) saveTransferTemplate(w http.ResponseWriter, r *http.Request) {
	var item TransferTemplate
	if !decodeJSON(w, r, &item) {
		return
	}
	item = normalizeTransferTemplate(item)
	policy, err := core.NormalizeConflictPolicy(item.ConflictPolicy)
	if err != nil {
		writeError(w, http.StatusBadRequest, "TEMPLATE_INVALID", "冲突策略无效", err.Error())
		return
	}
	item.ConflictPolicy = policy
	for i := range item.Tasks {
		policy, err := core.NormalizeConflictPolicy(item.Tasks[i].ConflictPolicy)
		if err != nil {
			writeError(w, http.StatusBadRequest, "TEMPLATE_INVALID", "冲突策略无效", err.Error())
			return
		}
		item.Tasks[i].ConflictPolicy = policy
		s.enrichTransferTemplateTaskProviders(&item.Tasks[i])
	}
	saved, err := s.templates.Save(item)
	if err != nil {
		writeError(w, http.StatusBadRequest, "TEMPLATE_SAVE_FAILED", "保存传输模板失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) enrichTransferTemplateTaskProviders(task *TransferTemplateTask) {
	enrich := func(id, path string, name, kind, location *string) {
		if provider, ok := s.manager.Get(id); ok {
			if *name == "" {
				*name = provider.Name()
			}
			if *kind == "" {
				*kind = provider.Kind()
			}
			if *location == "" {
				*location = provider.Location()
			}
			return
		}
		if *kind == "" && strings.HasPrefix(id, "local-") {
			*kind = "local"
		}
		if *kind == "local" && *location == "" && filepath.IsAbs(path) {
			*location = string(filepath.Separator)
		}
		if *kind == "local" && *name == "" {
			*name = localProviderName(*location)
		}
	}
	enrich(task.SourceProvider, task.SourcePath, &task.SourceProviderName, &task.SourceProviderKind, &task.SourceProviderLocation)
	enrich(task.TargetProvider, task.TargetPath, &task.TargetProviderName, &task.TargetProviderKind, &task.TargetProviderLocation)
}

func (s *Server) deleteTransferTemplate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/transfer-templates/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "TEMPLATE_NOT_FOUND", "模板不存在", "")
		return
	}
	if err := s.templates.Delete(id); err != nil {
		writeError(w, http.StatusNotFound, "TEMPLATE_NOT_FOUND", "模板不存在", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) runTransferTemplate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/transfer-templates/"), "/run")
	template, ok := s.templates.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "TEMPLATE_NOT_FOUND", "模板不存在", "")
		return
	}
	tasks := make([]core.TransferTask, 0, len(template.Tasks))
	failures := make([]string, 0)
	for _, item := range template.Tasks {
		source := templateProviderReference{
			ID: item.SourceProvider, Name: item.SourceProviderName,
			Kind: item.SourceProviderKind, Location: item.SourceProviderLocation, Path: item.SourcePath,
		}
		target := templateProviderReference{
			ID: item.TargetProvider, Name: item.TargetProviderName,
			Kind: item.TargetProviderKind, Location: item.TargetProviderLocation, Path: item.TargetPath,
		}
		if err := s.ensureTemplateProvider(source, "源"); err != nil {
			failures = append(failures, fmt.Sprintf("%s → %s: %v", item.SourcePath, item.TargetPath, err))
			continue
		}
		if err := s.ensureTemplateProvider(target, "目标"); err != nil {
			failures = append(failures, fmt.Sprintf("%s → %s: %v", item.SourcePath, item.TargetPath, err))
			continue
		}
		verify := item.Verify
		request := core.TransferRequest{
			SourceProvider: item.SourceProvider, SourcePath: item.SourcePath,
			TargetProvider: item.TargetProvider, TargetPath: item.TargetPath,
			Concurrency: item.Concurrency, ConflictPolicy: item.ConflictPolicy,
			Verify: &verify, Filter: item.Filter,
		}
		preserve := item.PreserveStructure
		request.PreserveStructure = &preserve
		task, err := s.transfers.Create(request)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s → %s: %v", item.SourcePath, item.TargetPath, err))
			continue
		}
		task.Blocks = nil
		tasks = append(tasks, task)
	}
	status := http.StatusCreated
	if len(tasks) == 0 && len(failures) > 0 {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{"tasks": tasks, "started": len(tasks), "failed": failures})
}

type templateProviderReference struct {
	ID       string
	Name     string
	Kind     string
	Location string
	Path     string
}

func (s *Server) ensureTemplateProvider(ref templateProviderReference, role string) error {
	if _, ok := s.manager.Get(ref.ID); ok {
		return nil
	}
	if ref.Kind == "" && strings.HasPrefix(ref.ID, "local-") {
		ref.Kind = "local"
	}
	if ref.Kind == "local" && ref.Location == "" {
		ref.Location = inferLocalTemplateRoot(ref.Path)
	}
	if ref.Kind == "local" {
		return s.ensureLocalTemplateProvider(ref, role)
	}
	return s.ensureTransferProvider(ref.ID, role)
}

func inferLocalTemplateRoot(providerPath string) string {
	providerPath = strings.TrimSpace(providerPath)
	if providerPath == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		normalized := strings.ReplaceAll(providerPath, "\\", "/")
		if normalized == "/home" || strings.HasPrefix(normalized, "/home/") {
			return `\\wsl.localhost\Ubuntu\`
		}
	}
	if filepath.IsAbs(providerPath) {
		return string(filepath.Separator)
	}
	return ""
}

func (s *Server) ensureLocalTemplateProvider(ref templateProviderReference, role string) error {
	if ref.ID == "" {
		return fmt.Errorf("%s本地标签无效", role)
	}
	root := strings.TrimSpace(ref.Location)
	if root == "" {
		return fmt.Errorf("%s本地标签已失效，请重新创建本地标签后新建任务", role)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("%s本地路径无效: %w", role, err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		if err != nil {
			return fmt.Errorf("%s本地目录不存在: %w", role, err)
		}
		return fmt.Errorf("%s本地路径不是目录: %s", role, root)
	}
	provider, err := core.NewLocalFSWithKind(ref.ID, localProviderNameOr(ref.Name, root), root, "local", "本地")
	if err != nil {
		return fmt.Errorf("%s本地标签恢复失败: %w", role, err)
	}
	s.manager.Add(provider)
	s.activity.Add("info", "local", "发布任务已恢复本地标签 "+provider.Name(), fmt.Sprintf("%s端 · %s", role, root))
	return nil
}

func localProviderNameOr(name, root string) string {
	name = strings.TrimSpace(name)
	if name != "" {
		return name
	}
	return localProviderName(root)
}

func localProviderName(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return "本地"
	}
	name := filepath.Base(filepath.Clean(root))
	if name == "." || name == string(filepath.Separator) || name == "" {
		return root
	}
	return name
}

func (s *Server) enqueueDirectory(source, target core.FileSystem, req core.TransferRequest, tasks *[]core.TransferTask, limit int) error {
	return s.enqueueDirectoryWalk(source, target, req, tasks, limit, true)
}

func (s *Server) enqueueDirectoryWalk(source, target core.FileSystem, req core.TransferRequest, tasks *[]core.TransferTask, limit int, ensureTarget bool) error {
	if len(*tasks) >= limit {
		return fmt.Errorf("目录中文件超过 %d 个限制", limit)
	}
	info, err := source.Stat(req.SourcePath)
	if err != nil {
		return err
	}
	preserveStructure := req.PreserveStructure == nil || *req.PreserveStructure
	if ensureTarget {
		resolved, skip, err := core.ResolveConflict(target, info, req.SourcePath, req.TargetPath, req.ConflictPolicy)
		if err != nil {
			return err
		}
		req.TargetPath = resolved
		if !skip {
			if existing, statErr := target.Stat(req.TargetPath); statErr == nil && existing.IsDir {
				// Reuse an existing directory; its children are handled by their
				// own conflict policy below.
			} else if statErr == nil {
				return fmt.Errorf("目标路径已存在且不是目录: %s", req.TargetPath)
			} else if err := target.Mkdir(req.TargetPath); err != nil {
				return err
			}
		}
	}
	entries, err := source.List(req.SourcePath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsLink {
			continue
		}
		child := req
		child.SourcePath = path.Join(req.SourcePath, entry.Name)
		child.TargetPath = path.Join(req.TargetPath, entry.Name)
		if entry.IsDir {
			if !preserveStructure {
				child.TargetPath = req.TargetPath
			}
			if err := s.enqueueDirectoryWalk(source, target, child, tasks, limit, preserveStructure); err != nil {
				return err
			}
			continue
		}
		relative := strings.TrimPrefix(child.SourcePath, strings.TrimSuffix(req.SourcePath, "/")+"/")
		if !matchesTransferFilter(relative, req.Filter) {
			continue
		}
		if !preserveStructure {
			child.TargetPath = path.Join(req.TargetPath, entry.Name)
		}
		if len(*tasks) >= limit {
			return fmt.Errorf("目录中文件超过 %d 个限制", limit)
		}
		// Keep directory fan-out conservative. SFTP/FTP providers already
		// serialize writes; one worker per child avoids bursty server failures.
		child.Concurrency = 1
		task, err := s.transfers.Create(child)
		if err != nil {
			return err
		}
		*tasks = append(*tasks, task)
	}
	return nil
}

func matchesTransferFilter(relative, filter string) bool {
	patterns := strings.FieldsFunc(filter, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ';' })
	if len(patterns) == 0 {
		return true
	}
	included := false
	hasInclude := false
	for _, raw := range patterns {
		pattern := strings.TrimSpace(raw)
		if pattern == "" {
			continue
		}
		exclude := strings.HasPrefix(pattern, "!")
		if exclude {
			pattern = strings.TrimSpace(strings.TrimPrefix(pattern, "!"))
		} else {
			hasInclude = true
		}
		matched, _ := path.Match(pattern, relative)
		if !matched {
			matched, _ = path.Match(pattern, path.Base(relative))
		}
		if matched && exclude {
			return false
		}
		if matched && !exclude {
			included = true
		}
	}
	return included || !hasInclude
}

func (s *Server) listTransfers(w http.ResponseWriter) {
	tasks := s.transfers.List()
	for i := range tasks {
		tasks[i].Blocks = nil
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (s *Server) clearTransfers(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	removed, err := s.transfers.Clear(status)
	if err != nil {
		writeError(w, http.StatusBadRequest, "TASK_CLEAR_FAILED", "无法清空任务历史", err.Error())
		return
	}
	label := map[string]string{"completed": "成功", "failed": "失败"}[status]
	s.activity.Add("info", "transfer", "已清空"+label+"任务", fmt.Sprintf("%d 条", removed))
	writeJSON(w, http.StatusOK, map[string]int{"removed": removed})
}

func (s *Server) transferAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/transfers/"), "/")
	if len(parts) != 2 {
		writeError(w, http.StatusNotFound, "ACTION_NOT_FOUND", "任务操作不存在", "")
		return
	}
	var err error
	switch parts[1] {
	case "pause":
		err = s.transfers.Pause(parts[0])
	case "resume":
		err = s.resumeTransfer(parts[0])
	default:
		writeError(w, http.StatusNotFound, "ACTION_NOT_FOUND", "任务操作不存在", "")
		return
	}
	if err != nil {
		if parts[1] == "resume" {
			if conflict, ok := hostKeyConflict(err); ok {
				writeJSON(w, http.StatusConflict, conflict)
				return
			}
		}
		writeError(w, http.StatusBadRequest, "ACTION_FAILED", "任务操作失败", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) resumeTransfer(id string) error {
	task, ok := s.transfers.Get(id)
	if !ok {
		return errors.New("任务不存在")
	}
	if err := s.ensureTransferProvider(task.SourceProvider, "源"); err != nil {
		return err
	}
	if err := s.ensureTransferProvider(task.TargetProvider, "目标"); err != nil {
		return err
	}
	return s.transfers.Resume(id)
}

func (s *Server) ensureTransferProvider(id, role string) error {
	defer s.lockSession(id)()
	if _, ok := s.manager.Get(id); ok {
		return nil
	}
	request, err := s.sessionStore.Request(id)
	if err != nil {
		if strings.HasPrefix(id, "local-") {
			return fmt.Errorf("%s本地标签已失效，请重新创建本地标签后新建任务", role)
		}
		return fmt.Errorf("%s会话不存在，无法恢复连接: %w", role, err)
	}
	connect := s.connectProvider
	if connect == nil {
		connect = s.manager.Connect
	}
	provider, err := connect(request)
	if err != nil {
		s.activity.Add("error", request.Protocol, "续传前连接失败 "+request.Name,
			fmt.Sprintf("%s端 · %s:%d · %v", role, request.Host, request.Port, err))
		return fmt.Errorf("%s会话“%s”连接失败: %w", role, request.Name, err)
	}
	if route := provider.Route; route != nil {
		s.activity.Add("info", "FRP", "续传前 · "+route.Label()+"已就绪", route.Node+" · "+route.Proxy)
	}
	s.activity.Add("info", request.Protocol, "续传前已连接 "+request.Name,
		fmt.Sprintf("%s端 · %s:%d", role, request.Host, request.Port))
	return nil
}

func (s *Server) deleteTransfer(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/transfers/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在", "")
		return
	}
	if err := s.transfers.Delete(id); err != nil {
		writeError(w, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	updates, unsubscribe := s.transfers.Subscribe()
	defer unsubscribe()
	logUpdates, unsubscribeLogs := s.activity.Subscribe()
	defer unsubscribeLogs()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	sendTasks := func() {
		tasks := s.transfers.List()
		for i := range tasks {
			tasks[i].Blocks = nil
		}
		data, _ := json.Marshal(tasks)
		_, _ = fmt.Fprintf(w, "event: tasks\ndata: %s\n\n", data)
		flusher.Flush()
	}
	sendLogs := func() {
		data, _ := json.Marshal(s.activity.List(500))
		_, _ = fmt.Fprintf(w, "event: logs\ndata: %s\n\n", data)
		flusher.Flush()
	}
	sendTasks()
	sendLogs()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-updates:
			sendTasks()
		case <-logUpdates:
			sendLogs()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "请求内容无效", err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message, detail string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message, "detail": detail})
}

func OpenBrowser(url string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		command = exec.Command("open", url)
	default:
		command = exec.Command("xdg-open", url)
	}
	return command.Start()
}

func DefaultDataDir() string {
	if runtime.GOOS == "windows" {
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			return filepath.Join(dir, "Floe")
		}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ".floe"
	}
	return filepath.Join(dir, "floe")
}

func LogServeError(err error) {
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("web server stopped", "error", err)
	}
}

var _ fs.FS = webFiles
