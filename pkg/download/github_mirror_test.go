package download

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	httpProtocol "github.com/GopeedLab/gopeed/internal/protocol/http"
	"github.com/GopeedLab/gopeed/pkg/base"
)

// TestResourceFetchDoesNotContactMirrorsWhenOfficialSucceeds makes sure a
// public resource is only requested from its official source. Racing the
// mirrors would disclose the client address to every configured mirror
// operator even though one request is enough.
func TestResourceFetchDoesNotContactMirrorsWhenOfficialSucceeds(t *testing.T) {
	var mu sync.Mutex
	var mirrorHits []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/mirror") {
			mu.Lock()
			mirrorHits = append(mirrorHits, r.URL.Path)
			mu.Unlock()
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	d := testBackendDownloader(t, &httpProtocol.FetcherManager{})
	cfg, _ := d.GetConfig()
	// The proxy forwards the request to the test server, so the official
	// source and the mirrors are served by the same handler.
	cfg.Proxy = &base.DownloaderProxyConfig{Enable: true, Scheme: "http", Host: strings.TrimPrefix(server.URL, "http://")}
	cfg.GithubMirror = &base.GithubMirrorConfig{Enabled: true, Mirrors: []base.GithubMirror{
		{Type: "ghProxy", URL: server.URL + "/mirror/bad"},
		{Type: "ghProxy", URL: server.URL + "/mirror/other"},
	}}
	if err := d.PutConfig(cfg); err != nil {
		t.Fatal(err)
	}

	body, err := d.fetchResource(context.Background(), "http://raw.githubusercontent.com/owner/repo/main/test.json", 1024, false, func(body []byte) error {
		if !json.Valid(body) {
			return errors.New("invalid JSON")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"ok":true}` {
		t.Fatalf("unexpected body %s", body)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(mirrorHits) != 0 {
		t.Fatalf("the mirrors must not be contacted, got %v", mirrorHits)
	}
}
