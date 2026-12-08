package bt

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/GopeedLab/gopeed/internal/fetcher"
	"github.com/GopeedLab/gopeed/internal/netguard"
	"github.com/anacrolix/torrent/metainfo"
)

// ProbeTrackers implements fetcher.TrackerHealthChecker.
//
// An empty info hash means a health check. The probe then uses a dummy hash,
// so a tracker learns that somebody from this address checked its health but
// nothing about which torrent is being looked for.
//
// A real info hash is only used for a task the user already started, and the
// result is read only: the probe never changes the client and never
// announces anything on behalf of the task.
func (fm *FetcherManager) ProbeTrackers(ctx context.Context, rawConfig json.RawMessage, infoHash string) ([]fetcher.TrackerHealth, error) {
	var hash []byte
	if strings.TrimSpace(infoHash) != "" {
		decoded, err := hex.DecodeString(strings.TrimSpace(infoHash))
		if err != nil || len(decoded) != 20 {
			return nil, fmt.Errorf("invalid info hash")
		}
		hash = decoded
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

	probes := ProbeTrackers(ctx, trackers, ProbeOptions{InfoHash: hash})
	results := make([]fetcher.TrackerHealth, 0, len(probes))
	for _, probe := range probes {
		results = append(results, fetcher.TrackerHealth{
			URL:           probe.URL,
			OK:            probe.OK,
			LatencyMs:     probe.LatencyMs,
			Complete:      probe.Complete,
			Incomplete:    probe.Incomplete,
			Peers:         probe.Peers,
			Error:         probe.Error,
			Skipped:       probe.Skipped,
			Reason:        probe.Reason,
			PeerAddresses: peerAddresses(probe.PeerAddresses),
		})
	}
	return results, nil
}

// peerAddresses converts the probe addresses into the shared type.
func peerAddresses(addresses []PeerAddress) []fetcher.PeerAddress {
	if len(addresses) == 0 {
		return nil
	}
	converted := make([]fetcher.PeerAddress, 0, len(addresses))
	for _, address := range addresses {
		converted = append(converted, fetcher.PeerAddress{IP: address.IP, Port: address.Port})
	}
	return converted
}

// HealthyTrackers filters a probe result down to the trackers that answered.
func HealthyTrackers(results []fetcher.TrackerHealth) []string {
	healthy := make([]string, 0, len(results))
	for _, result := range results {
		if result.OK {
			healthy = append(healthy, result.URL)
		}
	}
	return healthy
}

// SwarmSummaryFor aggregates the peers of a probe run into the view the task
// statistics page shows.
func SwarmSummaryFor(results []fetcher.TrackerHealth) SwarmSummary {
	probes := make([]TrackerProbe, 0, len(results))
	for _, result := range results {
		probes = append(probes, TrackerProbe{
			URL:        result.URL,
			OK:         result.OK,
			Complete:   result.Complete,
			Incomplete: result.Incomplete,
			Peers:      result.Peers,
		})
	}
	return SummarizePeers(probes)
}

// ParseInfoHash converts a hex info hash into the metainfo hash type.
func ParseInfoHash(value string) (metainfo.Hash, error) {
	decoded, err := hex.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return metainfo.Hash{}, err
	}
	if len(decoded) != 20 {
		return metainfo.Hash{}, fmt.Errorf("invalid info hash length")
	}
	var hash metainfo.Hash
	copy(hash[:], decoded)
	return hash, nil
}

// validateMetadataProviders checks the shape of the configured metadata
// provider URLs. The addresses are checked when a provider is actually
// contacted, not here: a configuration save must not depend on a DNS
// lookup.
func validateMetadataProviders(providers []string) error {
	if len(providers) > MetadataProviderLimit {
		return fmt.Errorf("too many metadata providers")
	}
	for _, provider := range providers {
		trimmed := strings.TrimSpace(provider)
		if trimmed == "" {
			continue
		}
		if err := netguard.ValidateURLFormat(trimmed); err != nil {
			return fmt.Errorf("invalid metadata provider %q: %w", trimmed, err)
		}
	}
	return nil
}
