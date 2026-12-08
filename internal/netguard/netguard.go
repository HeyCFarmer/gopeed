// Package netguard rejects network targets that point back at the device.
//
// User supplied URLs (tracker announce endpoints, metadata providers, GitHub
// mirrors) are fetched by the downloader. Without a check, a URL such as
// http://127.0.0.1:9999/api/v1/config would make the application request its
// own local services, and a hostname that resolves to a private address would
// reach other devices on the network.
//
// The check resolves the host, rejects every address that is not a public
// unicast address, and can pin the connection to the validated address so the
// name cannot be re-resolved to something else in between.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrPrivateTarget is returned when a target resolves to an address that is
// not reachable from the public internet.
var ErrPrivateTarget = errors.New("private or local network target is not allowed")

// PublicIPs resolves a host and returns its addresses, but only when every
// one of them is a public unicast address. A host that mixes public and
// private addresses is rejected as well, because the connection could land
// on the private one.
func PublicIPs(ctx context.Context, host string) ([]net.IPAddr, error) {
	if host == "" {
		return nil, fmt.Errorf("empty host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return nil, ErrPrivateTarget
		}
		return []net.IPAddr{{IP: ip}}, nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("target has no addresses")
	}
	for _, ip := range ips {
		if !isPublicIP(ip.IP) {
			return nil, ErrPrivateTarget
		}
	}
	return ips, nil
}

func isPublicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() &&
		!ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsUnspecified()
}

// ValidateURL checks that a URL is an http(s) URL without credentials that
// resolves to a public address.
func ValidateURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("URL scheme %q is not allowed", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("URL has no host")
	}
	if u.User != nil {
		return fmt.Errorf("URL must not contain credentials")
	}
	_, err = PublicIPs(ctx, u.Hostname())
	return err
}

// ValidateHostPort checks a "host:port" pair the same way. It is used for
// the DHT bootstrap nodes, which are not URLs.
func ValidateHostPort(ctx context.Context, hostPort string) error {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		return fmt.Errorf("invalid host:port %q: %w", hostPort, err)
	}
	_, err = PublicIPs(ctx, host)
	return err
}

// PinnedDialContext returns a dialer that only connects to the addresses it
// validated. The name is resolved once and the connection goes to the
// validated address, so a name that changes its answer between the check and
// the connection cannot reach a private address.
func PinnedDialContext(ctx context.Context, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := PublicIPs(ctx, host)
		if err != nil {
			return nil, err
		}
		var last error
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			last = err
		}
		return nil, last
	}
}

// SafeClient returns an HTTP client whose connections are pinned to the
// validated addresses and which refuses to follow a redirect to another
// scheme or to a private target.
func SafeClient(timeout time.Duration, maxRedirects int) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           PinnedDialContext(context.Background(), timeout),
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     false,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("redirect to scheme %q is not allowed", req.URL.Scheme)
			}
			if req.URL.User != nil {
				return fmt.Errorf("redirect must not contain credentials")
			}
			// A redirect must not lead into the private network either.
			if _, err := PublicIPs(req.Context(), req.URL.Hostname()); err != nil {
				return fmt.Errorf("redirect target is not allowed: %w", err)
			}
			return nil
		},
	}
}

// ValidateURLFormat checks the shape of a URL without resolving it. It is
// used when a configuration is saved, where a DNS lookup would be slow and
// could fail for reasons that have nothing to do with the configuration.
func ValidateURLFormat(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("URL scheme %q is not allowed", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("URL has no host")
	}
	if u.User != nil {
		return fmt.Errorf("URL must not contain credentials")
	}
	return nil
}

// SafeClientAllowPrivate returns a client that may connect to private and
// loopback addresses. It is used for the endpoints the user configured on
// purpose, such as a local indexer.
func SafeClientAllowPrivate(timeout time.Duration, maxRedirects int) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: timeout}).DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("redirect to scheme %q is not allowed", req.URL.Scheme)
			}
			if req.URL.User != nil {
				return fmt.Errorf("redirect must not contain credentials")
			}
			return nil
		},
	}
}

// ValidateUserConfiguredURL checks a URL that the user typed in on purpose.
//
// Unlike a tracker from a subscription list, such a URL is not untrusted: the
// user points it at a specific service of their own, for example a Jackett
// instance running on the same machine. Private and loopback addresses are
// therefore allowed, so the service is reachable. The scheme and the
// credential rules still apply.
func ValidateUserConfiguredURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("URL scheme %q is not allowed", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("URL has no host")
	}
	if u.User != nil {
		return fmt.Errorf("URL must not contain credentials")
	}
	return nil
}

// NormalizeTrackerURL trims a tracker URL and rejects the shapes that are
// not usable announce endpoints.
func NormalizeTrackerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("empty tracker URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid tracker URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "udp", "ws", "wss":
	default:
		return "", fmt.Errorf("tracker URL scheme %q is not allowed", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("tracker URL has no host")
	}
	if u.User != nil {
		return "", fmt.Errorf("tracker URL must not contain credentials")
	}
	return trimmed, nil
}
