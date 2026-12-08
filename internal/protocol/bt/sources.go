package bt

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/GopeedLab/gopeed/internal/fetcher"
	"github.com/GopeedLab/gopeed/internal/netguard"
)

// ---------------------------------------------------------------------------
// Peer connectivity
// ---------------------------------------------------------------------------

// PeerReachability is the result of a TCP probe against one peer address.
type PeerReachability struct {
	IP        string `json:"ip"`
	Port      int    `json:"port"`
	Reachable bool   `json:"reachable"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
}

// CheckPeers probes the given peer addresses and reports which of them
// answer. It is the difference between "the swarm is dead" and "this
// network cannot reach the swarm".
func CheckPeers(ctx context.Context, peers []PeerAddress, timeout time.Duration) []PeerReachability {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	results := make([]PeerReachability, 0, len(peers))
	for _, peer := range peers {
		results = append(results, checkPeer(ctx, peer, timeout))
	}
	return results
}

func checkPeer(ctx context.Context, peer PeerAddress, timeout time.Duration) PeerReachability {
	result := PeerReachability{IP: peer.IP, Port: peer.Port}
	// The address comes from a tracker, so it must not be allowed to point
	// back at this device.
	if _, err := netguard.PublicIPs(ctx, peer.IP); err != nil {
		result.Error = err.Error()
		return result
	}
	address := net.JoinHostPort(peer.IP, strconv.Itoa(peer.Port))
	dialer := &net.Dialer{Timeout: timeout}
	started := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", address)
	result.LatencyMs = time.Since(started).Milliseconds()
	if err != nil {
		result.Error = err.Error()
		return result
	}
	_ = conn.Close()
	result.Reachable = true
	return result
}

// ---------------------------------------------------------------------------
// Alternative source search
// ---------------------------------------------------------------------------

// SearchEndpointLimit caps how many indexers can be configured.
const SearchEndpointLimit = 8

// SearchEndpoint describes one configured indexer.
type SearchEndpoint struct {
	// Name is shown in the interface.
	Name string `json:"name"`
	// URL is the Torznab compatible search endpoint.
	URL string `json:"url"`
	// APIKey is the Torznab api key, when the endpoint needs one.
	APIKey string `json:"apiKey"`
}

// torznabFeed is the subset of the Torznab response that is used.
type torznabFeed struct {
	Channel struct {
		Items []torznabItem `xml:"item"`
	} `xml:"channel"`
}

type torznabItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Enclosure   struct {
		URL    string `xml:"url,attr"`
		Length string `xml:"length,attr"`
		Type   string `xml:"type,attr"`
	} `xml:"enclosure"`
	Attributes []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"attr"`
}

// ListTrackersPeers implements fetcher.TrackerPeerLister.
//
// It asks the trackers which peers they know for the info hash. The addresses
// come from the trackers, so they are the only ones that may be probed later.
func (fm *FetcherManager) ListTrackersPeers(ctx context.Context, rawConfig json.RawMessage, infoHash string) ([]fetcher.PeerAddress, error) {
	hash, err := ParseInfoHash(infoHash)
	if err != nil {
		return nil, fmt.Errorf("invalid info hash")
	}
	cfg := fm.DefaultConfig().(*config)
	if len(rawConfig) > 0 {
		if err := json.Unmarshal(rawConfig, cfg); err != nil {
			return nil, err
		}
	}
	trackers := cfg.effectiveTrackers()
	if len(trackers) == 0 {
		return nil, fmt.Errorf("no trackers to probe")
	}
	probes := ProbeTrackers(ctx, trackers, ProbeOptions{InfoHash: hash[:]})
	unique := make(map[string]fetcher.PeerAddress)
	for _, probe := range probes {
		if !probe.OK {
			continue
		}
		for _, peer := range probe.PeerAddresses {
			key := fmt.Sprintf("%s:%d", peer.IP, peer.Port)
			if _, ok := unique[key]; !ok {
				unique[key] = fetcher.PeerAddress{IP: peer.IP, Port: peer.Port}
			}
		}
	}
	addresses := make([]fetcher.PeerAddress, 0, len(unique))
	for _, peer := range unique {
		addresses = append(addresses, peer)
	}
	sort.Slice(addresses, func(i, j int) bool {
		if addresses[i].IP != addresses[j].IP {
			return addresses[i].IP < addresses[j].IP
		}
		return addresses[i].Port < addresses[j].Port
	})
	return addresses, nil
}

// CheckPeers implements fetcher.PeerReachabilityChecker.
func (fm *FetcherManager) CheckPeers(ctx context.Context, peers []fetcher.PeerAddress) ([]fetcher.PeerReachability, error) {
	converted := make([]PeerAddress, 0, len(peers))
	for _, peer := range peers {
		converted = append(converted, PeerAddress{IP: peer.IP, Port: peer.Port})
	}
	results := CheckPeers(ctx, converted, 5*time.Second)
	out := make([]fetcher.PeerReachability, 0, len(results))
	for _, result := range results {
		out = append(out, fetcher.PeerReachability{
			IP:        result.IP,
			Port:      result.Port,
			Reachable: result.Reachable,
			LatencyMs: result.LatencyMs,
			Error:     result.Error,
		})
	}
	return out, nil
}

// SearchSources implements fetcher.ProtocolSourceFinder.
func (fm *FetcherManager) SearchSources(ctx context.Context, rawConfig json.RawMessage, request fetcher.SourceSearchRequest) ([]fetcher.SourceCandidate, error) {
	cfg := fm.DefaultConfig().(*config)
	if len(rawConfig) > 0 {
		if err := json.Unmarshal(rawConfig, cfg); err != nil {
			return nil, err
		}
	}
	endpoints := cfg.SearchEndpointsList
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("no search endpoint is configured")
	}
	if strings.TrimSpace(request.Query) == "" {
		return nil, fmt.Errorf("the search query is empty")
	}
	limit := request.Limit
	if limit <= 0 {
		limit = 25
	}

	seen := make(map[string]bool)
	candidates := make([]fetcher.SourceCandidate, 0, limit)
	// The sources that were collected ahead of time come first. They need
	// no query and they work without an indexer.
	for _, candidate := range cfg.PreCollectedSources {
		if seen[candidate.DownloadURL] {
			continue
		}
		seen[candidate.DownloadURL] = true
		scored := candidate
		scoreCandidate(&scored, request)
		candidates = append(candidates, scored)
	}
	for _, endpoint := range endpoints {
		items, err := queryTorznab(ctx, endpoint, request.Query)
		if err != nil {
			continue
		}
		for _, item := range items {
			if seen[item.DownloadURL] {
				continue
			}
			seen[item.DownloadURL] = true
			scoreCandidate(&item, request)
			candidates = append(candidates, item)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].MatchScore != candidates[j].MatchScore {
			return candidates[i].MatchScore > candidates[j].MatchScore
		}
		if candidates[i].Seeders != candidates[j].Seeders {
			return candidates[i].Seeders > candidates[j].Seeders
		}
		return candidates[i].Name < candidates[j].Name
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	return candidates, nil
}

// ScoreCandidate rates how well a candidate matches the wanted torrent.
//
// The score is deliberately strict. A different release of the same movie is
// not a substitute: it can be a different cut, a lower quality encode or
// something that was never meant to be shared. The interface shows the score
// so the user can judge.
func scoreCandidate(candidate *fetcher.SourceCandidate, request fetcher.SourceSearchRequest) {
	if candidate.InfoHash != "" && strings.EqualFold(candidate.InfoHash, request.InfoHash) {
		candidate.SameInfoHash = true
		candidate.MatchScore = 100
		candidate.MatchReasons = append(candidate.MatchReasons, "same info hash")
		return
	}
	score := 0
	reasons := make([]string, 0, 3)

	// The total size is the strongest signal for a bit exact copy.
	if request.Size > 0 && candidate.Size > 0 {
		difference := candidate.Size - request.Size
		if difference < 0 {
			difference = -difference
		}
		ratio := float64(difference) / float64(request.Size)
		switch {
		case ratio == 0:
			score += 50
			reasons = append(reasons, "same total size")
		case ratio < 0.001:
			score += 35
			reasons = append(reasons, "size within 0.1%")
		case ratio < 0.01:
			score += 15
			reasons = append(reasons, "size within 1%")
		}
	}

	// The release name carries the resolution and the release group.
	query := normalizeReleaseName(request.Query)
	name := normalizeReleaseName(candidate.Name)
	if query != "" && name != "" {
		if query == name {
			score += 30
			reasons = append(reasons, "same release name")
		} else if strings.Contains(name, query) || strings.Contains(query, name) {
			score += 15
			reasons = append(reasons, "similar release name")
		} else {
			shared := sharedTags(query, name)
			if shared > 0 {
				score += shared * 5
				reasons = append(reasons, fmt.Sprintf("%d shared release tag(s)", shared))
			}
		}
	}
	candidate.MatchScore = score
	candidate.MatchReasons = reasons
}

// queryTorznab asks one Torznab compatible endpoint for a search term.
func queryTorznab(ctx context.Context, endpoint SearchEndpoint, query string) ([]fetcher.SourceCandidate, error) {
	parsed, err := url.Parse(endpoint.URL)
	if err != nil {
		return nil, err
	}
	values := parsed.Query()
	values.Set("q", query)
	values.Set("t", "search")
	if endpoint.APIKey != "" {
		values.Set("apikey", endpoint.APIKey)
	}
	parsed.RawQuery = values.Encode()

	// The endpoint was typed in by the user for this purpose, so it may
	// point at a service on the local network, for example a Jackett
	// instance on the same machine.
	if err := netguard.ValidateUserConfiguredURL(ctx, parsed.String()); err != nil {
		return nil, err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	client := netguard.SafeClientAllowPrivate(15*time.Second, 3)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, fmt.Errorf("search endpoint returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return parseTorznab(body)
}

// parseTorznab reads a Torznab feed.
func parseTorznab(body []byte) ([]fetcher.SourceCandidate, error) {
	var feed torznabFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("invalid search response: %w", err)
	}
	candidates := make([]fetcher.SourceCandidate, 0, len(feed.Channel.Items))
	for _, item := range feed.Channel.Items {
		candidate := fetcher.SourceCandidate{
			Name:        strings.TrimSpace(item.Title),
			DownloadURL: item.Enclosure.URL,
		}
		if candidate.DownloadURL == "" {
			candidate.DownloadURL = item.Link
		}
		if length, err := strconv.ParseInt(item.Enclosure.Length, 10, 64); err == nil {
			candidate.Size = length
		}
		for _, attribute := range item.Attributes {
			switch strings.ToLower(attribute.Name) {
			case "size":
				if value, err := strconv.ParseInt(attribute.Value, 10, 64); err == nil {
					candidate.Size = value
				}
			case "seeders":
				if value, err := strconv.Atoi(attribute.Value); err == nil {
					candidate.Seeders = value
				}
			case "peers", "leechers":
				if value, err := strconv.Atoi(attribute.Value); err == nil {
					candidate.Leechers = value
				}
			case "infohash":
				candidate.InfoHash = strings.ToLower(attribute.Value)
			}
		}
		if candidate.Name == "" || candidate.DownloadURL == "" {
			continue
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

// normalizeReleaseName strips the decoration a release group adds.
func normalizeReleaseName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ToLower(name)
	// Remove a bracketed group prefix.
	for _, open := range []string{"【", "[", "("} {
		if index := strings.Index(name, open); index == 0 {
			for _, close := range []string{"】", "]", ")"} {
				if end := strings.Index(name[index:], close); end > 0 {
					name = name[index+end+len(close):]
					break
				}
			}
			break
		}
	}
	// Collapse the separators into single spaces.
	name = strings.NewReplacer(".", " ", "_", " ", "-", " ").Replace(name)
	return strings.Join(strings.Fields(name), " ")
}

// sharedTags counts the release tags two names have in common.
func sharedTags(a string, b string) int {
	set := make(map[string]bool)
	for _, tag := range strings.Fields(a) {
		set[tag] = true
	}
	shared := 0
	for _, tag := range strings.Fields(b) {
		if set[tag] {
			shared++
		}
	}
	return shared
}
