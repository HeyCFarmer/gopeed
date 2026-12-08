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
	"sync"
	"time"

	"github.com/GopeedLab/gopeed/internal/netguard"
)

// TrackerProbe is the result of asking one tracker about one info hash.
type TrackerProbe struct {
	URL        string `json:"url"`
	OK         bool   `json:"ok"`
	LatencyMs  int64  `json:"latencyMs"`
	Complete   int    `json:"complete"`
	Incomplete int    `json:"incomplete"`
	Peers      int    `json:"peers"`
	Error      string `json:"error,omitempty"`
	// Skipped is set when the tracker was not probed, for example because it
	// is a UDP tracker or because it points at a private address.
	Skipped bool   `json:"skipped,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// PeerAddresses are the peers this tracker reported. They are not part
	// of the JSON payload, the aggregated view is sent instead.
	PeerAddresses []PeerAddress `json:"-"`
}

// PeerAddress is one peer address returned by a tracker.
type PeerAddress struct {
	IP   string `json:"ip"`
	Port int    `json:"port"`
}

// ProbeOptions tunes a tracker probe run.
type ProbeOptions struct {
	// InfoHash is the hash the trackers are asked about. A nil or zero hash
	// makes the probe use a dummy hash, which is what a health check needs:
	// the tracker then learns nothing about what the user downloads.
	InfoHash []byte
	// MaxTrackers caps how many trackers are contacted.
	MaxTrackers int
	// Concurrency caps how many requests run at the same time.
	Concurrency int
	// Timeout is the per request timeout.
	Timeout time.Duration
}

// ProbeTrackers asks the trackers about the info hash and reports what each
// one answered.
//
// The announce list of a torrent is a snapshot from the time the torrent was
// created. A tracker keeps a global hash table, so trackers that never saw
// the torrent may still know peers for its hash. Probing a wider set of
// trackers therefore finds peers that the announce list alone cannot reach.
func ProbeTrackers(ctx context.Context, trackers []string, opts ProbeOptions) []TrackerProbe {
	if opts.MaxTrackers <= 0 {
		opts.MaxTrackers = 256
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 12
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 8 * time.Second
	}

	infoHash := opts.InfoHash
	if len(infoHash) != 20 {
		// A health check must not disclose which torrent is being looked at.
		infoHash = dummyInfoHash()
	}

	candidates := make([]string, 0, len(trackers))
	seen := make(map[string]bool, len(trackers))
	for _, tracker := range trackers {
		normalized, err := netguard.NormalizeTrackerURL(tracker)
		if err != nil {
			candidates = append(candidates, "")
			continue
		}
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		candidates = append(candidates, normalized)
		if len(candidates) >= opts.MaxTrackers {
			break
		}
	}

	results := make([]TrackerProbe, len(candidates))
	var wg sync.WaitGroup
	semaphore := make(chan struct{}, opts.Concurrency)

	for index, tracker := range candidates {
		if tracker == "" {
			results[index] = TrackerProbe{Skipped: true, Reason: "invalid tracker URL"}
			continue
		}
		wg.Add(1)
		go func(index int, tracker string) {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
			case <-ctx.Done():
				results[index] = TrackerProbe{URL: tracker, Error: ctx.Err().Error()}
				return
			}
			defer func() { <-semaphore }()
			results[index] = probeTracker(ctx, tracker, infoHash, opts.Timeout)
		}(index, tracker)
	}
	wg.Wait()

	return results
}

// SwarmSummary aggregates the peer addresses reported by the trackers.
type SwarmSummary struct {
	// UniquePeers is the number of distinct peer addresses.
	UniquePeers int `json:"uniquePeers"`
	// AliveTrackers is the number of trackers that answered.
	AliveTrackers int `json:"aliveTrackers"`
	// ProbedTrackers is the number of trackers that were contacted.
	ProbedTrackers int `json:"probedTrackers"`
	// BestComplete is the highest seeder count any tracker reported.
	BestComplete int `json:"bestComplete"`
	// BestIncomplete is the highest leecher count any tracker reported.
	BestIncomplete int `json:"bestIncomplete"`
	// Peers lists the unique peer addresses and how many trackers know them.
	Peers []PeerInfo `json:"peers"`
}

// PeerInfo is one unique peer and the trackers that reported it.
type PeerInfo struct {
	IP         string   `json:"ip"`
	Port       int      `json:"port"`
	TrackerNum int      `json:"trackerNum"`
	Trackers   []string `json:"trackers"`
}

// SummarizePeers merges the peer addresses of the probes into a unique list.
func SummarizePeers(results []TrackerProbe) SwarmSummary {
	summary := SwarmSummary{ProbedTrackers: len(results)}
	byAddress := make(map[string]*PeerInfo)
	trackerOf := make(map[string]map[string]bool)

	for _, result := range results {
		if !result.OK {
			continue
		}
		summary.AliveTrackers++
		if result.Complete > summary.BestComplete {
			summary.BestComplete = result.Complete
		}
		if result.Incomplete > summary.BestIncomplete {
			summary.BestIncomplete = result.Incomplete
		}
		for _, peer := range result.PeerAddresses {
			key := fmt.Sprintf("%s:%d", peer.IP, peer.Port)
			if _, ok := byAddress[key]; !ok {
				byAddress[key] = &PeerInfo{IP: peer.IP, Port: peer.Port}
				trackerOf[key] = make(map[string]bool)
			}
			trackerOf[key][result.URL] = true
		}
	}

	for key, info := range byAddress {
		for tracker := range trackerOf[key] {
			info.Trackers = append(info.Trackers, tracker)
		}
		info.TrackerNum = len(info.Trackers)
		summary.Peers = append(summary.Peers, *info)
	}
	summary.UniquePeers = len(summary.Peers)
	return summary
}

// dummyInfoHash is the hash used by a health check. It is a valid but unused
// hash, so the tracker answers with an empty swarm and learns nothing about
// the user.
func dummyInfoHash() []byte {
	hash := make([]byte, 20)
	for i := range hash {
		hash[i] = byte(i * 7)
	}
	return hash
}

// validateTrackerTarget rejects a tracker that points back at this device.
// It is a variable so the tests can point it at a loopback tracker.
var validateTrackerTarget = netguard.ValidateURL

// validateMetadataTarget rejects a metadata provider that points back at this
// device. It is a variable so the tests can point it at a loopback provider.
var validateMetadataTarget = netguard.ValidateURL

// trackerHTTPClient builds the client for a tracker request. It is a variable
// so the tests can reach a loopback tracker.
var trackerHTTPClient = func(timeout time.Duration) *http.Client {
	return netguard.SafeClient(timeout, 3)
}

// metadataHTTPClient builds the client for a metadata request. It is a
// variable so the tests can reach a loopback provider.
var metadataHTTPClient = func(timeout time.Duration) *http.Client {
	return netguard.SafeClient(timeout, 3)
}

func probeTracker(ctx context.Context, tracker string, infoHash []byte, timeout time.Duration) TrackerProbe {
	result := TrackerProbe{URL: tracker}

	// Only the HTTP announce endpoints can be probed. A UDP tracker has no
	// query interface, and a ws tracker is not worth the complexity here.
	if !strings.HasPrefix(tracker, "http://") && !strings.HasPrefix(tracker, "https://") {
		result.Skipped = true
		result.Reason = "not an HTTP announce endpoint"
		return result
	}

	// The tracker URL comes from a user supplied list, so it must not be
	// allowed to point back at this device.
	if err := validateTrackerTarget(ctx, tracker); err != nil {
		result.Skipped = true
		result.Reason = err.Error()
		return result
	}

	started := time.Now()
	requestURL, err := announceURL(tracker, infoHash)
	if err != nil {
		result.Error = err.Error()
		return result
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	request.Header.Set("User-Agent", "Gopeed-Tracker-Probe/1.0")
	request.Header.Set("Accept", "*/*")

	client := trackerHTTPClient(timeout)
	response, err := client.Do(request)
	if err != nil {
		result.Error = err.Error()
		result.LatencyMs = time.Since(started).Milliseconds()
		return result
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		result.Error = err.Error()
		result.LatencyMs = time.Since(started).Milliseconds()
		return result
	}
	result.LatencyMs = time.Since(started).Milliseconds()

	reply, err := decodeBencode(body)
	if err != nil {
		result.Error = "unexpected announce response"
		return result
	}
	if reason, ok := reply["failure reason"].([]byte); ok && len(reason) > 0 {
		result.Error = string(reason)
		return result
	}
	result.OK = true
	result.Complete = bencodeInt(reply["complete"])
	result.Incomplete = bencodeInt(reply["incomplete"])
	result.PeerAddresses = decodePeers(reply["peers"])
	// Some trackers keep the IPv6 peers in their own field.
	if raw6, ok := reply["peers6"].([]byte); ok {
		result.PeerAddresses = append(result.PeerAddresses, decodeCompactPeers6(raw6)...)
	}
	// Drop the placeholder addresses some trackers report.
	routable := result.PeerAddresses[:0]
	for _, peer := range result.PeerAddresses {
		if isRoutablePeer(peer) {
			routable = append(routable, peer)
		}
	}
	result.PeerAddresses = routable
	result.Peers = len(result.PeerAddresses)
	return result
}

// announceURL builds an announce request for an info hash.
func announceURL(tracker string, infoHash []byte) (string, error) {
	parsed, err := url.Parse(tracker)
	if err != nil {
		return "", err
	}
	query := parsed.Query()
	query.Set("info_hash", string(infoHash))
	query.Set("peer_id", "-GP0000-"+strings.Repeat("0", 12))
	query.Set("port", "6881")
	query.Set("uploaded", "0")
	query.Set("downloaded", "0")
	query.Set("left", "0")
	query.Set("compact", "1")
	query.Set("numwant", "200")
	query.Set("event", "started")
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// decodePeers reads the peers of an announce response, both the compact form
// and the dictionary form.
//
// The compact form is a list of six byte entries: four address bytes and two
// port bytes. Some trackers put IPv6 entries into the same field, so the
// length decides how the bytes are grouped.
func decodePeers(value any) []PeerAddress {
	switch typed := value.(type) {
	case []byte:
		return decodeCompactPeers(typed)
	case []any:
		peers := make([]PeerAddress, 0, len(typed))
		for _, entry := range typed {
			dict, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			ip, ok := dict["ip"].([]byte)
			if !ok || len(ip) == 0 {
				continue
			}
			peers = append(peers, PeerAddress{IP: string(ip), Port: bencodeInt(dict["port"])})
		}
		return peers
	default:
		return nil
	}
}

// decodeCompactPeers groups the raw bytes into peer entries.
//
// Six bytes are an IPv4 address, eighteen bytes are an IPv6 address. A length
// that fits both is ambiguous, so the bytes are inspected: an IPv6 entry
// starts with ten zero bytes when it is an IPv4 mapped address.
func decodeCompactPeers(raw []byte) []PeerAddress {
	if len(raw) == 0 {
		return nil
	}
	size := 6
	if len(raw)%6 != 0 && len(raw)%18 == 0 {
		size = 18
	} else if len(raw)%18 == 0 && looksLikeIPv6(raw) {
		size = 18
	}
	peers := make([]PeerAddress, 0, len(raw)/size)
	for offset := 0; offset+size <= len(raw); offset += size {
		entry := raw[offset : offset+size]
		if size == 18 {
			peers = append(peers, PeerAddress{IP: formatIPv6(entry[:16]), Port: int(entry[16])<<8 | int(entry[17])})
			continue
		}
		ip := fmt.Sprintf("%d.%d.%d.%d", entry[0], entry[1], entry[2], entry[3])
		peers = append(peers, PeerAddress{IP: ip, Port: int(entry[4])<<8 | int(entry[5])})
	}
	return peers
}

// decodeCompactPeers6 groups the raw bytes into IPv6 peer entries. Every
// entry is eighteen bytes: sixteen address bytes and two port bytes.
func decodeCompactPeers6(raw []byte) []PeerAddress {
	if len(raw) < 18 {
		return nil
	}
	peers := make([]PeerAddress, 0, len(raw)/18)
	for offset := 0; offset+18 <= len(raw); offset += 18 {
		entry := raw[offset : offset+18]
		peers = append(peers, PeerAddress{
			IP:   formatIPv6(entry[:16]),
			Port: int(entry[16])<<8 | int(entry[17]),
		})
	}
	return peers
}

// looksLikeIPv6 reports whether the raw bytes are a list of IPv4 mapped IPv6
// entries.
func looksLikeIPv6(raw []byte) bool {
	if len(raw) < 18 {
		return false
	}
	for _, b := range raw[:10] {
		if b != 0 {
			return false
		}
	}
	return raw[10] == 0xff && raw[11] == 0xff
}

// formatIPv6 renders the sixteen address bytes of an IPv6 peer. An IPv4
// mapped address is rendered as its IPv4 form so the same peer is not
// counted twice.
func formatIPv6(raw []byte) string {
	if len(raw) == 16 {
		mapped := true
		for _, b := range raw[:10] {
			if b != 0 {
				mapped = false
				break
			}
		}
		if mapped && raw[10] == 0xff && raw[11] == 0xff {
			return fmt.Sprintf("%d.%d.%d.%d", raw[12], raw[13], raw[14], raw[15])
		}
	}
	groups := make([]string, 0, 8)
	for i := 0; i+2 <= len(raw); i += 2 {
		groups = append(groups, fmt.Sprintf("%x", int(raw[i])<<8|int(raw[i+1])))
	}
	return strings.Join(groups, ":")
}

// isRoutablePeer rejects the placeholder addresses some trackers return.
func isRoutablePeer(peer PeerAddress) bool {
	if peer.IP == "" || peer.Port <= 0 || peer.Port > 65535 {
		return false
	}
	if ip := net.ParseIP(peer.IP); ip != nil {
		if ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.Equal(net.IPv4bcast) {
			return false
		}
	}
	return true
}

func bencodeInt(value any) int {
	switch typed := value.(type) {
	case int64:
		return int(typed)
	case int:
		return typed
	default:
		return 0
	}
}

// ---------------------------------------------------------------------------
// Minimal bencode decoder
// ---------------------------------------------------------------------------

func decodeBencode(data []byte) (map[string]any, error) {
	value, rest, err := decodeBencodeValue(data)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("trailing data in bencoded response")
	}
	dict, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("announce response is not a dictionary")
	}
	return dict, nil
}

func decodeBencodeValue(data []byte) (any, []byte, error) {
	if len(data) == 0 {
		return nil, nil, errors.New("unexpected end of bencoded data")
	}
	switch {
	case data[0] == 'i':
		// An integer is "i" followed by digits and an "e". The terminator
		// must be found by scanning the digits, because the byte after the
		// number can be the start of a string that contains an "e".
		end := 1
		if end < len(data) && data[end] == '-' {
			end++
		}
		for end < len(data) && data[end] >= '0' && data[end] <= '9' {
			end++
		}
		if end >= len(data) || data[end] != 'e' {
			return nil, nil, errors.New("unterminated integer")
		}
		number, err := strconv.ParseInt(string(data[1:end]), 10, 64)
		if err != nil {
			return nil, nil, err
		}
		return number, data[end+1:], nil
	case data[0] == 'l':
		rest := data[1:]
		list := []any{}
		for {
			if len(rest) == 0 {
				return nil, nil, errors.New("unterminated list")
			}
			if rest[0] == 'e' {
				return list, rest[1:], nil
			}
			value, remainder, err := decodeBencodeValue(rest)
			if err != nil {
				return nil, nil, err
			}
			list = append(list, value)
			rest = remainder
		}
	case data[0] == 'd':
		rest := data[1:]
		dict := map[string]any{}
		for {
			if len(rest) == 0 {
				return nil, nil, errors.New("unterminated dictionary")
			}
			if rest[0] == 'e' {
				return dict, rest[1:], nil
			}
			key, remainder, err := decodeBencodeValue(rest)
			if err != nil {
				return nil, nil, err
			}
			keyBytes, ok := key.([]byte)
			if !ok {
				return nil, nil, errors.New("dictionary key is not a string")
			}
			value, remainder, err := decodeBencodeValue(remainder)
			if err != nil {
				return nil, nil, err
			}
			dict[string(keyBytes)] = value
			rest = remainder
		}
	case data[0] >= '0' && data[0] <= '9':
		colon := bytes.IndexByte(data, ':')
		if colon < 0 {
			return nil, nil, errors.New("invalid string length")
		}
		length, err := strconv.Atoi(string(data[:colon]))
		if err != nil || length < 0 {
			return nil, nil, errors.New("invalid string length")
		}
		start := colon + 1
		if start+length > len(data) {
			return nil, nil, errors.New("string is truncated")
		}
		return data[start : start+length], data[start+length:], nil
	default:
		return nil, nil, fmt.Errorf("unexpected bencode marker %q", data[0])
	}
}
