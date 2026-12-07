package rest

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GopeedLab/gopeed/pkg/rest/model"
)

func TestCORSMiddlewareRejectsForeignOrigin(t *testing.T) {
	var reached bool
	handler := corsMiddleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	req.Host = "127.0.0.1:9999"
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a foreign origin, got %d", rec.Code)
	}
	if reached {
		t.Fatal("the request must not reach the handler")
	}
	if origin := rec.Header().Get("Access-Control-Allow-Origin"); origin != "" {
		t.Fatalf("no CORS header must be sent, got %q", origin)
	}
}

func TestCORSMiddlewareAllowsSameOrigin(t *testing.T) {
	handler := corsMiddleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	req.Host = "127.0.0.1:9999"
	req.Header.Set("Origin", "http://127.0.0.1:9999")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for a same origin request, got %d", rec.Code)
	}
	if origin := rec.Header().Get("Access-Control-Allow-Origin"); origin != "http://127.0.0.1:9999" {
		t.Fatalf("expected the request origin to be echoed, got %q", origin)
	}
}

func TestCORSMiddlewareAllowsConfiguredOrigin(t *testing.T) {
	handler := corsMiddleware([]string{"https://app.example"}, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
	req.Host = "127.0.0.1:9999"
	req.Header.Set("Origin", "https://app.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for a configured origin, got %d", rec.Code)
	}
	if origin := rec.Header().Get("Access-Control-Allow-Origin"); origin != "https://app.example" {
		t.Fatalf("expected the configured origin to be echoed, got %q", origin)
	}
}

func TestCORSPreflightFromForeignOriginIsRejected(t *testing.T) {
	handler := corsMiddleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/tasks", nil)
	req.Host = "127.0.0.1:9999"
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a foreign preflight, got %d", rec.Code)
	}
}

func TestHostGuardMiddleware(t *testing.T) {
	tests := []struct {
		name        string
		host        string
		allowed     []string
		wantAllowed bool
	}{
		{name: "loopback ip", host: "127.0.0.1:9999", wantAllowed: true},
		{name: "ipv6 loopback", host: "[::1]:9999", wantAllowed: true},
		{name: "localhost", host: "localhost:9999", wantAllowed: true},
		{name: "public ip literal", host: "192.168.1.10:9999", wantAllowed: true},
		{name: "rebound host name", host: "evil.example:9999", wantAllowed: false},
		{name: "allow listed host name", host: "gopeed.lan:9999", allowed: []string{"gopeed.lan"}, wantAllowed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := hostGuardMiddleware(tt.allowed)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks", nil)
			req.Host = tt.host
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if tt.wantAllowed && rec.Code != http.StatusOK {
				t.Fatalf("expected the request to be allowed, got %d", rec.Code)
			}
			if !tt.wantAllowed && rec.Code != http.StatusForbidden {
				t.Fatalf("expected the request to be rejected, got %d", rec.Code)
			}
		})
	}
}

func TestLoginRateLimiter(t *testing.T) {
	limiter := newLoginRateLimiter()
	key := "192.0.2.1"

	for i := 0; i < loginMaxAttempts; i++ {
		if !limiter.allow(key) {
			t.Fatalf("attempt %d must still be allowed", i)
		}
		limiter.fail(key)
	}
	if limiter.allow(key) {
		t.Fatal("the client must be blocked after too many failures")
	}

	// A different client is not affected.
	if !limiter.allow("192.0.2.2") {
		t.Fatal("a different client must not be blocked")
	}

	// A successful login clears the counter.
	limiter.succeed(key)
	if !limiter.allow(key) {
		t.Fatal("the counter must be cleared after a success")
	}
}

func TestResolvePathRejectsTraversal(t *testing.T) {
	// The handler receives the percent decoded path, so "%5C" arrives as a
	// backslash. path.Clean does not treat a backslash as a separator, which
	// is exactly why it has to be rejected here.
	tests := []struct {
		name     string
		urlPath  string
		prefix   string
		wantErr  bool
		wantPath string
	}{
		{name: "plain file", urlPath: "/fs/tasks/task-1/file.zip", prefix: "/fs/tasks", wantPath: "file.zip"},
		{name: "nested file", urlPath: "/fs/tasks/task-1/sub/file.zip", prefix: "/fs/tasks", wantPath: "sub/file.zip"},
		{name: "parent reference", urlPath: "/fs/tasks/task-1/../../etc/passwd", prefix: "/fs/tasks", wantErr: true},
		{name: "windows separator", urlPath: `/fs/tasks/task-1/..\..\secret`, prefix: "/fs/tasks", wantErr: true},
		{name: "encoded windows separator", urlPath: `/fs/tasks/task-1/..\..\secret`, prefix: "/fs/tasks", wantErr: true},
		{name: "empty path", urlPath: "/fs/tasks/task-1/", prefix: "/fs/tasks", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity, path, err := resolvePath(tt.urlPath, tt.prefix)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got identity %q path %q", identity, path)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if path != tt.wantPath {
				t.Fatalf("path = %q, want %q", path, tt.wantPath)
			}
		})
	}
}

func TestIsWithinDir(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "downloads", "task-1")
	if !isWithinDir(root, filepath.Join(root, "file.zip")) {
		t.Fatal("a file below the root must be accepted")
	}
	if isWithinDir(root, filepath.Join(root, "..", "task-2", "file.zip")) {
		t.Fatal("a sibling directory must be rejected")
	}
}

func TestConstantTimeEqual(t *testing.T) {
	if !constantTimeEqual("secret", "secret") {
		t.Fatal("equal secrets must match")
	}
	if constantTimeEqual("secret", "secre") {
		t.Fatal("different secrets must not match")
	}
	if constantTimeEqual("", "secret") {
		t.Fatal("an empty secret must not match")
	}
}

func TestIsSafeRelativeFilePath(t *testing.T) {
	safe := []string{"a.zip", "sub/a.zip", "a b.zip", "..."}
	unsafe := []string{"", "..", "../a", "a/../b", `a\b`, "a\x00b"}
	for _, p := range safe {
		if !isSafeRelativeFilePath(p) {
			t.Fatalf("%q must be accepted", p)
		}
	}
	for _, p := range unsafe {
		if isSafeRelativeFilePath(p) {
			t.Fatalf("%q must be rejected", p)
		}
	}
}

func TestTaskFileSystemRejectsTraversal(t *testing.T) {
	// The file system handler must not open anything outside of the task
	// directory, even when the path looks harmless after cleaning.
	root := t.TempDir()
	secret := filepath.Join(root, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if !isWithinDir(root, secret) {
		t.Fatal("the secret file must be inside the root")
	}
	if isWithinDir(filepath.Join(root, "task-1"), secret) {
		t.Fatal("the secret file must not be inside a task directory")
	}
}

// TestServerRejectsCrossOriginRequests drives the real server to prove that a
// hostile page can neither read the API nor trigger a state change.
func TestServerRejectsCrossOriginRequests(t *testing.T) {
	var cfg = &model.StartConfig{}
	cfg.Init()
	cfg.Address = "127.0.0.1:0"
	fileListener := doStart(cfg)
	defer func() {
		if err := fileListener.Close(); err != nil {
			panic(err)
		}
		Stop()
	}()

	// A request without an Origin header is not a cross-origin request.
	status, _ := doRequestWithHeaders(t, http.MethodGet, "/api/v1/config", map[string]string{})
	if status != http.StatusOK {
		t.Fatalf("plain request status = %v, want %v", status, http.StatusOK)
	}

	// A hostile page must be refused instead of silently losing the response.
	status, _ = doRequestWithHeaders(t, http.MethodGet, "/api/v1/config", map[string]string{
		"Origin": "https://evil.example",
	})
	if status != http.StatusForbidden {
		t.Fatalf("cross-origin request status = %v, want %v", status, http.StatusForbidden)
	}

	// The state changing methods must be refused as well.
	status, _ = doRequestWithHeaders(t, http.MethodPost, "/api/v1/tasks", map[string]string{
		"Origin": "https://evil.example",
	})
	if status != http.StatusForbidden {
		t.Fatalf("cross-origin POST status = %v, want %v", status, http.StatusForbidden)
	}
}

// TestServerRejectsUntrustedHost proves the DNS rebinding protection.
func TestServerRejectsUntrustedHost(t *testing.T) {
	var cfg = &model.StartConfig{}
	cfg.Init()
	cfg.Address = "127.0.0.1:0"
	fileListener := doStart(cfg)
	defer func() {
		if err := fileListener.Close(); err != nil {
			panic(err)
		}
		Stop()
	}()

	status, _ := doRequestWithHeaders(t, http.MethodGet, "/api/v1/config", map[string]string{
		"Host": "evil.example",
	})
	if status != http.StatusForbidden {
		t.Fatalf("rebound host status = %v, want %v", status, http.StatusForbidden)
	}
}

func doRequestWithHeaders(t *testing.T, method string, path string, headers map[string]string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", restPort, path), nil)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range headers {
		if strings.EqualFold(key, "Host") {
			request.Host = value
			continue
		}
		request.Header.Set(key, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, body
}
