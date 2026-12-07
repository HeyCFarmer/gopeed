package webview

import (
	"fmt"
	"net/url"
	"strings"
)

// allowedNavigationSchemes lists the URL schemes a WebView page is allowed
// to navigate to.
//
// A "file://" URL would let extension code read arbitrary local files
// through the rendered document, so it is not part of the list. Custom
// schemes can launch external handlers and are rejected as well.
var allowedNavigationSchemes = map[string]bool{
	"http":  true,
	"https": true,
	"data":  true,
	"blob":  true,
	"about": true,
}

// ValidateNavigationURL rejects a URL that the WebView must not open.
func ValidateNavigationURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("navigation url is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid navigation url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		return fmt.Errorf("navigation url %q has no scheme", raw)
	}
	if !allowedNavigationSchemes[scheme] {
		return fmt.Errorf("navigation url scheme %q is not allowed", scheme)
	}
	return nil
}
