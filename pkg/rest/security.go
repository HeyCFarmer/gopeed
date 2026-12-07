package rest

import (
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/GopeedLab/gopeed/pkg/rest/model"
)

// defaultCORSAllowedHeaders lists the request headers a browser is allowed to
// send on a cross-origin API call.
var defaultCORSAllowedHeaders = []string{
	"Accept", "Content-Type", "Authorization", "X-Api-Token",
	"Mcp-Method", "Mcp-Name", "Mcp-Protocol-Version", "Mcp-Session-Id", "Last-Event-ID",
}

var defaultCORSAllowedMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

// isLoopbackAddress reports whether a "host:port" listen address only accepts
// connections from the local machine.
func isLoopbackAddress(address string) bool {
	return model.IsLoopbackAddress(address)
}

// originHostPort extracts the host:port part of an Origin header value.
func originHostPort(origin string) string {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return ""
	}
	// Strip the scheme. An Origin is always scheme://host[:port].
	if idx := strings.Index(origin, "://"); idx >= 0 {
		origin = origin[idx+3:]
	}
	origin = strings.TrimSuffix(origin, "/")
	if origin == "" {
		return ""
	}
	// Reject anything that still carries a path or userinfo, it is not a
	// valid origin and must not be treated as same-origin.
	if strings.ContainsAny(origin, "/?#@") {
		return ""
	}
	return origin
}

// corsMiddleware restricts cross-origin browser access.
//
// A request without an Origin header is not a browser cross-origin request
// and is passed through unchanged. A request whose Origin matches the host it
// was sent to is same-origin and is allowed. Every other origin is rejected
// with 403 unless it was explicitly allowed, so a hostile page can neither
// read the API nor trigger a state change through it.
func corsMiddleware(allowedOrigins []string, exposedHeaders []string) func(http.Handler) http.Handler {
	allowed := make(map[string]bool, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		origin = strings.TrimSpace(origin)
		if origin != "" {
			allowed[strings.ToLower(origin)] = true
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}
			normalized := strings.ToLower(strings.TrimSpace(origin))
			sameOrigin := originHostPort(origin) != "" && strings.EqualFold(originHostPort(origin), r.Host)
			if !sameOrigin && !allowed[normalized] {
				// Refuse the request instead of only dropping the CORS
				// headers: dropping them would still let the page trigger
				// the state change.
				writeForbidden(w)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Add("Vary", "Origin")
			if len(exposedHeaders) > 0 {
				w.Header().Set("Access-Control-Expose-Headers", strings.Join(exposedHeaders, ", "))
			}
			if r.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Allow-Methods", strings.Join(defaultCORSAllowedMethods, ", "))
				w.Header().Set("Access-Control-Allow-Headers", strings.Join(defaultCORSAllowedHeaders, ", "))
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// allowedRequestHost reports whether the Host header of a request may be
// trusted.
//
// IP literals and loopback names are always accepted because they cannot be
// pointed at the server by DNS. Any other name must be listed explicitly,
// otherwise a page could use DNS rebinding to make the browser talk to the
// local server under an attacker controlled name.
func allowedRequestHost(hostHeader string, allowedHosts []string) bool {
	host := strings.TrimSpace(hostHeader)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	name := strings.ToLower(host)
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	for _, allowed := range allowedHosts {
		allowed = strings.ToLower(strings.TrimSpace(allowed))
		if allowed == "" {
			continue
		}
		if allowed == name {
			return true
		}
	}
	return false
}

// hostGuardMiddleware rejects requests whose Host header is not trusted.
func hostGuardMiddleware(allowedHosts []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowedRequestHost(r.Host, allowedHosts) {
				writeForbidden(w)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeForbidden(w http.ResponseWriter) {
	WriteStatusJson(w, http.StatusForbidden, model.NewErrorResult("forbidden", model.CodeForbidden))
}

// constantTimeEqual compares two secrets without leaking their length or
// content through the comparison time. Both sides are hashed first so a
// length mismatch cannot be observed either.
func constantTimeEqual(a string, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// loginRateLimiter throttles failed web login attempts per client address.
type loginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string]*loginAttempt
	now      func() time.Time
}

type loginAttempt struct {
	count int
	reset time.Time
}

const (
	loginMaxAttempts  = 5
	loginWindow        = 5 * time.Minute
	loginBlockDuration = 15 * time.Minute
)

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{attempts: make(map[string]*loginAttempt), now: time.Now}
}

// allow reports whether a login attempt from the given key may proceed.
func (l *loginRateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	attempt, ok := l.attempts[key]
	if !ok {
		return true
	}
	if now.After(attempt.reset) {
		delete(l.attempts, key)
		return true
	}
	return attempt.count < loginMaxAttempts
}

// fail records a failed attempt and reports whether the client is now
// blocked for the next loginWindow.
func (l *loginRateLimiter) fail(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	attempt, ok := l.attempts[key]
	if !ok || now.After(attempt.reset) {
		attempt = &loginAttempt{reset: now.Add(loginWindow)}
		l.attempts[key] = attempt
	}
	attempt.count++
	return attempt.count >= loginMaxAttempts
}

// succeed clears the failure counter for a key.
func (l *loginRateLimiter) succeed(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

// clientKey builds the rate limiting key for a request.
func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
