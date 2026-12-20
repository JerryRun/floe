package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"floe/internal/core"
)

func TestMarkdownPreviewAssetsBundled(t *testing.T) {
	assets := map[string]string{
		"web/assets/vendor/marked.min.js": "marked v15.0.12",
		"web/assets/vendor/purify.min.js": "DOMPurify 3.2.6",
	}
	for file, marker := range assets {
		data, err := webFiles.ReadFile(file)
		if err != nil {
			t.Fatalf("read bundled asset %s: %v", file, err)
		}
		if !strings.Contains(string(data), marker) {
			t.Errorf("bundled asset %s does not contain %q", file, marker)
		}
	}
}

func TestPreviewUIIsBundledAndSandboxed(t *testing.T) {
	data, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, marker := range []string{"editorPreviewToggle", "htmlViewportPreset", "pdfDialog", "toolboxPanel", "data-preview-reload", `sandbox="allow-scripts"`} {
		if !strings.Contains(page, marker) {
			t.Errorf("bundled preview UI does not contain %q", marker)
		}
	}
	if strings.Contains(page, "visibility</span>") {
		t.Fatal("preview button still relies on the missing visibility font ligature")
	}
	if strings.Contains(page, "allow-same-origin") {
		t.Fatal("HTML preview iframe must not share the Floe origin")
	}
}

func TestPDFViewerAssetsBundled(t *testing.T) {
	for _, file := range []string{
		"web/assets/vendor/pdfjs/build/pdf.min.mjs",
		"web/assets/vendor/pdfjs/build/pdf.worker.min.mjs",
		"web/assets/vendor/pdfjs/web/pdf_viewer.mjs",
		"web/assets/vendor/pdfjs/web/pdf_viewer.css",
		"web/assets/vendor/pdfjs/LICENSE",
	} {
		data, err := webFiles.ReadFile(file)
		if err != nil || len(data) == 0 {
			t.Errorf("PDF.js asset %s is not bundled: %v", file, err)
		}
	}
}

func TestMemoryWorkbenchUIIsBundled(t *testing.T) {
	data, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, marker := range []string{"memoryPanel", "memorySearch", "memoryFullscreen", "memorySettingsDialog"} {
		if !strings.Contains(page, marker) {
			t.Errorf("bundled memory UI does not contain %q", marker)
		}
	}
}

func TestServerUsesFriendlyLocalhostURL(t *testing.T) {
	url, err := friendlyLoopbackOrigin("127.0.0.1:47667")
	if err != nil {
		t.Fatal(err)
	}
	if url != "http://localhost:47667" {
		t.Fatalf("friendly URL = %q", url)
	}
}

func TestLocalAccessDoesNotRequireSessionOrCSRF(t *testing.T) {
	server := &Server{origin: "http://localhost:47667"}
	request := httptest.NewRequest(http.MethodPost, server.origin+"/api/v1/files/mkdir", nil)
	request.Header.Set("Origin", server.origin)
	response := httptest.NewRecorder()
	server.requireLocalAccess(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("local request status = %d, want %d", response.Code, http.StatusNoContent)
	}
}

func TestLocalHostAcceptsLocalhostAndNumericLoopback(t *testing.T) {
	server := &Server{origin: "http://localhost:47667"}
	for _, host := range []string{"localhost:47667", "127.0.0.1:47667", "[::1]:47667"} {
		if !server.isLocalHost(host) {
			t.Errorf("isLocalHost(%q) = false, want true", host)
		}
	}
	for _, host := range []string{"example.com:47667", "localhost:12345", "localhost"} {
		if server.isLocalHost(host) {
			t.Errorf("isLocalHost(%q) = true, want false", host)
		}
	}
}

// A peer can stop responding after login (for example, a laptop moves
// between networks). It must not hold the Windows single-instance lock.
func TestShutdownDoesNotWaitForRemoteSFTPEOF(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	port, pin := sshFixture(t, release)
	m := core.NewManager()
	p, err := m.Connect(core.ConnectRequest{Host: "127.0.0.1", Port: port, User: "tester", Password: "fixture-password", Fingerprint: pin})
	if err != nil {
		t.Fatal(err)
	}
	fs, _ := m.Get(p.ID)
	// Also open the separate transfer channel.
	if _, err := fs.OpenRead("/missing"); err == nil {
		t.Fatal("unexpected file")
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = m.Close() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("closing SFTP blocked on peer EOF")
	}
}
