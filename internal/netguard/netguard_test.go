package netguard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateURLRejectsPrivateTargets(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "loopback", url: "http://127.0.0.1:9999/api/v1/config"},
		{name: "loopback name", url: "http://localhost:9999/announce"},
		{name: "private range", url: "http://192.168.1.10/announce"},
		{name: "link local", url: "http://169.254.169.254/latest/meta-data"},
		{name: "unspecified", url: "http://0.0.0.0:80/x"},
		{name: "ipv6 loopback", url: "http://[::1]:9999/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateURL(context.Background(), tt.url); err == nil {
				t.Fatalf("%s must be rejected", tt.url)
			}
		})
	}
}

func TestValidateURLRejectsBadShapes(t *testing.T) {
	tests := []string{
		"file:///etc/passwd",
		"ftp://example.com/x",
		"gopher://example.com/x",
		"http://user:pass@example.com/x",
		"not a url at all",
		"http://",
	}
	for _, raw := range tests {
		if err := ValidateURLFormat(raw); err == nil {
			t.Fatalf("%s must be rejected", raw)
		}
	}
}

func TestValidateURLFormatAcceptsPublicShapes(t *testing.T) {
	for _, raw := range []string{"http://tracker.example.com/announce", "https://tracker.example.com:443/announce"} {
		if err := ValidateURLFormat(raw); err != nil {
			t.Fatalf("%s must be accepted: %v", raw, err)
		}
	}
}

func TestValidateHostPortRejectsPrivate(t *testing.T) {
	if err := ValidateHostPort(context.Background(), "127.0.0.1:6881"); err == nil {
		t.Fatal("a loopback bootstrap node must be rejected")
	}
	if err := ValidateHostPort(context.Background(), "not-a-host-port"); err == nil {
		t.Fatal("a malformed bootstrap node must be rejected")
	}
}

// The safe client must not follow a redirect into a private address.
func TestSafeClientRejectsPrivateRedirect(t *testing.T) {
	client := SafeClient(2, 3)
	redirect, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:9999/secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CheckRedirect(redirect, []*http.Request{{}}); err == nil {
		t.Fatal("a redirect to a private address must be refused")
	}
}

// The safe client refuses to connect to a private address at all. A test
// server on the loopback interface is therefore not reachable through it,
// which is the intended behaviour.
func TestSafeClientRefusesLoopbackTarget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	defer server.Close()

	client := SafeClient(2, 3)
	response, err := client.Get(server.URL)
	if err == nil {
		response.Body.Close()
		t.Fatal("the safe client must not reach a loopback target")
	}
}

func TestNormalizeTrackerURL(t *testing.T) {
	for _, raw := range []string{
		"http://tracker.example.com/announce",
		"https://tracker.example.com:443/announce",
		"udp://tracker.example.com:1337/announce",
		"wss://tracker.example.com/announce",
	} {
		if _, err := NormalizeTrackerURL(raw); err != nil {
			t.Fatalf("%s must be accepted: %v", raw, err)
		}
	}
	for _, raw := range []string{"", "javascript:alert(1)", "http://user:pass@host/x", "not a url"} {
		if _, err := NormalizeTrackerURL(raw); err == nil {
			t.Fatalf("%s must be rejected", raw)
		}
	}
}
