package bt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/GopeedLab/gopeed/internal/netguard"
	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent/metainfo"
)

// DHTBootstrapLimit caps how many bootstrap nodes can be configured.
const DHTBootstrapLimit = 16

// ParseDhtBootstrapNodes validates the configured DHT bootstrap nodes and
// converts them into the addresses the DHT library expects.
//
// A bootstrap node is a "host:port" pair. It is a plain address, not a URL,
// so it is validated with the same private address rules that apply to every
// other user supplied target.
func ParseDhtBootstrapNodes(ctx context.Context, values []string) ([]dht.Addr, error) {
	if len(values) > DHTBootstrapLimit {
		return nil, fmt.Errorf("too many DHT bootstrap nodes")
	}
	addrs := make([]dht.Addr, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		host, port, err := ParseHostPort(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid DHT bootstrap node %q: %w", trimmed, err)
		}
		if seen[trimmed] {
			continue
		}
		if err := netguard.ValidateHostPort(ctx, trimmed); err != nil {
			return nil, fmt.Errorf("invalid DHT bootstrap node %q: %w", trimmed, err)
		}
		seen[trimmed] = true
		ip := net.ParseIP(host)
		if ip == nil {
			// A name was given. The DHT library needs an address, so the
			// name is resolved once and the address is used from then on.
			resolved, err := netguard.PublicIPs(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("invalid DHT bootstrap node %q: %w", trimmed, err)
			}
			ip = resolved[0].IP
		}
		addrs = append(addrs, dht.NewAddr(&net.UDPAddr{IP: ip, Port: port}))
	}
	return addrs, nil
}

// ParseHostPort splits a "host:port" pair.
func ParseHostPort(value string) (string, int, error) {
	host, portText, err := net.SplitHostPort(value)
	if err != nil {
		return "", 0, err
	}
	if host == "" {
		return "", 0, errors.New("host is empty")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port %q", portText)
	}
	return host, port, nil
}

// ---------------------------------------------------------------------------
// Metadata providers
// ---------------------------------------------------------------------------

// MetadataProviderLimit caps how many metadata providers can be configured.
const MetadataProviderLimit = 8

// metadataSizeLimit is the largest metadata document that is accepted.
const metadataSizeLimit = 4 << 20

// MetadataProviderResult describes the outcome of one provider request.
type MetadataProviderResult struct {
	URL     string `json:"url"`
	OK      bool   `json:"ok"`
	Elapsed int64  `json:"elapsedMs"`
	Error   string `json:"error,omitempty"`
}

// FetchMetadataFromProviders asks the providers for the metadata of an info
// hash and returns the first document whose hash matches.
//
// The hash check is mandatory. Without it a provider could serve the metadata
// of a completely different torrent: the user would download something else
// while believing the hash matched, and the hash would lose its meaning for
// every other peer in the swarm.
func FetchMetadataFromProviders(ctx context.Context, providers []string, infoHash metainfo.Hash) (*metainfo.MetaInfo, []MetadataProviderResult, error) {
	if len(providers) > MetadataProviderLimit {
		return nil, nil, fmt.Errorf("too many metadata providers")
	}
	results := make([]MetadataProviderResult, 0, len(providers))
	var lastErr error
	for _, provider := range providers {
		trimmed := strings.TrimSpace(provider)
		if trimmed == "" {
			continue
		}
		result := MetadataProviderResult{URL: trimmed}
		started := time.Now()
		meta, err := fetchMetadata(ctx, trimmed, infoHash)
		result.Elapsed = time.Since(started).Milliseconds()
		if err != nil {
			result.Error = err.Error()
			results = append(results, result)
			lastErr = err
			continue
		}
		result.OK = true
		results = append(results, result)
		return meta, results, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no metadata provider was configured")
	}
	return nil, results, lastErr
}

func fetchMetadata(ctx context.Context, provider string, infoHash metainfo.Hash) (*metainfo.MetaInfo, error) {
	if err := validateMetadataTarget(ctx, provider); err != nil {
		return nil, err
	}
	requestURL, err := metadataURL(provider, infoHash)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "Gopeed-Metadata/1.0")

	client := metadataHTTPClient(10 * time.Second)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metadata provider returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, metadataSizeLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > metadataSizeLimit {
		return nil, errors.New("metadata document is too large")
	}
	meta, err := metainfo.Load(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("invalid metadata document: %w", err)
	}
	actual := meta.HashInfoBytes()
	if actual != infoHash {
		return nil, fmt.Errorf("metadata hash mismatch, expected %s got %s", infoHash.HexString(), actual.HexString())
	}
	return meta, nil
}

// metadataURL builds the request URL for a metadata provider.
func metadataURL(provider string, infoHash metainfo.Hash) (string, error) {
	parsed, err := url.Parse(provider)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("info_hash", string(infoHash[:]))
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// MagnetMetadataProviders extracts the metadata sources a magnet link
// carries. BEP-9 calls them "exact source" (xs) and "acceptable source"
// (as), both are URLs that serve the torrent metadata.
func MagnetMetadataProviders(magnet string) []string {
	parsed, err := url.Parse(magnet)
	if err != nil {
		return nil
	}
	query := parsed.Query()
	var providers []string
	for _, key := range []string{"xs", "as"} {
		for _, value := range query[key] {
			value = strings.TrimSpace(value)
			if value != "" {
				providers = append(providers, value)
			}
		}
	}
	return providers
}
