package webview

import "testing"

func TestValidateNavigationURL(t *testing.T) {
	allowed := []string{
		"http://example.com",
		"https://example.com/page?a=1",
		"https://example.com:8443/x",
		"data:text/html,<h1>hi</h1>",
		"blob:https://example.com/1234",
		"about:blank",
	}
	for _, raw := range allowed {
		if err := ValidateNavigationURL(raw); err != nil {
			t.Fatalf("%q must be allowed: %v", raw, err)
		}
	}

	rejected := []string{
		"",
		"   ",
		"file:///etc/passwd",
		"file:///home/user/.ssh/id_rsa",
		"FILE:///etc/passwd",
		"javascript:alert(1)",
		"ftp://example.com/x",
		"chrome://settings",
		"gopeed://download",
		"example.com/no-scheme",
	}
	for _, raw := range rejected {
		if err := ValidateNavigationURL(raw); err == nil {
			t.Fatalf("%q must be rejected", raw)
		}
	}
}
