package download

import "testing"

func TestValidateWebhookURL(t *testing.T) {
	allowed := []string{
		"http://127.0.0.1:8080/hook",
		"https://example.com/hook",
		"http://192.168.1.10:9000/hook",
	}
	for _, raw := range allowed {
		if err := validateWebhookURL(raw); err != nil {
			t.Fatalf("%q must be allowed: %v", raw, err)
		}
	}

	rejected := []string{
		"",
		"file:///etc/passwd",
		"ftp://example.com/x",
		"gopher://example.com/x",
		"javascript:alert(1)",
		"example.com/hook",
		"http://user:pass@example.com/hook",
	}
	for _, raw := range rejected {
		if err := validateWebhookURL(raw); err == nil {
			t.Fatalf("%q must be rejected", raw)
		}
	}
}
