package bt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)


// allowLoopbackTarget lets the tests reach a tracker or provider that runs on
// the loopback interface. The guard itself is covered by its own tests.
func allowLoopbackTarget(t *testing.T) {
	t.Helper()
	previousValidate := validateTrackerTarget
	previousMetadata := validateMetadataTarget
	previousClient := trackerHTTPClient
	previousMetadataClient := metadataHTTPClient
	validateTrackerTarget = func(context.Context, string) error { return nil }
	validateMetadataTarget = func(context.Context, string) error { return nil }
	trackerHTTPClient = func(timeout time.Duration) *http.Client {
		return &http.Client{Timeout: timeout}
	}
	metadataHTTPClient = func(timeout time.Duration) *http.Client {
		return &http.Client{Timeout: timeout}
	}
	t.Cleanup(func() {
		validateTrackerTarget = previousValidate
		validateMetadataTarget = previousMetadata
		trackerHTTPClient = previousClient
		metadataHTTPClient = previousMetadataClient
	})
}

// announceServer starts a tracker that answers with the given seeder and
// leecher counts and one peer.
func announceServer(t *testing.T, complete, incomplete int, peerIP string, peerPort int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		hash := query.Get("info_hash")
		if hash == "" {
			t.Error("the announce request has no info_hash")
		}
		// The compact peer form is four bytes of address and two of port.
		body := "d8:completei" + itoa(complete) + "e" +
			"10:incompletei" + itoa(incomplete) + "e" +
			"5:peers6:" + string(compactPeer(peerIP, peerPort)) + "e"
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

func compactPeer(ip string, port int) []byte {
	parts := strings.Split(ip, ".")
	out := make([]byte, 0, 6)
	for _, part := range parts {
		value := 0
		for _, c := range part {
			value = value*10 + int(c-'0')
		}
		out = append(out, byte(value))
	}
	return append(out, byte(port>>8), byte(port&0xff))
}

// A health check must not disclose the torrent the user is interested in.
func TestProbeTrackersHealthCheckUsesDummyHash(t *testing.T) {
	allowLoopbackTarget(t)
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Query().Get("info_hash"))
		w.Write([]byte("d8:completei0 10:incompletei0e"))
	}))
	defer server.Close()

	real := strings.Repeat("ab", 20)
	results := ProbeTrackers(context.Background(), []string{server.URL}, ProbeOptions{
		InfoHash:  []byte(real)[:20],
		MaxTrackers: 4,
	})
	if len(results) != 1 {
		t.Fatalf("expected one result, got %d", len(results))
	}
	if len(seen) != 1 {
		t.Fatalf("expected one request, got %d", len(seen))
	}
	if seen[0] == real {
		t.Fatal("the health check announced the real info hash")
	}
	if len(seen[0]) != 20 {
		t.Fatalf("the health check must use a 20 byte hash, got %d", len(seen[0]))
	}
}

// A swarm probe uses the real hash of the task.
func TestProbeTrackersSwarmUsesRealHash(t *testing.T) {
	allowLoopbackTarget(t)
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Query().Get("info_hash"))
		w.Write([]byte("d8:completei7 10:incompletei3e"))
	}))
	defer server.Close()

	real := strings.Repeat("cd", 10)
	ProbeTrackers(context.Background(), []string{server.URL}, ProbeOptions{
		InfoHash:  []byte(real),
		MaxTrackers: 4,
	})
	if len(seen) != 1 || seen[0] != real {
		t.Fatalf("the swarm probe must announce the real info hash, got %v", seen)
	}
}

func TestProbeTrackersReportsSwarmAndPeers(t *testing.T) {
	allowLoopbackTarget(t)
	server := announceServer(t, 7, 3, "203.0.113.7", 6881)
	results := ProbeTrackers(context.Background(), []string{server.URL}, ProbeOptions{Timeout: 3 * time.Second})
	if len(results) != 1 {
		t.Fatalf("expected one result, got %d", len(results))
	}
	result := results[0]
	if !result.OK {
		t.Fatalf("the tracker should have answered: %+v", result)
	}
	if result.Complete != 7 || result.Incomplete != 3 {
		t.Fatalf("unexpected swarm counts: %+v", result)
	}
	if len(result.PeerAddresses) != 1 {
		t.Fatalf("expected one peer, got %v", result.PeerAddresses)
	}
	if result.PeerAddresses[0].IP != "203.0.113.7" || result.PeerAddresses[0].Port != 6881 {
		t.Fatalf("unexpected peer: %+v", result.PeerAddresses[0])
	}
}

func TestProbeTrackersSkipsUdpAndPrivateTrackers(t *testing.T) {
	results := ProbeTrackers(context.Background(), []string{
		"udp://tracker.example.com:1337/announce",
		"http://127.0.0.1:9999/announce",
	}, ProbeOptions{Timeout: 2 * time.Second})
	if len(results) != 2 {
		t.Fatalf("expected two results, got %d", len(results))
	}
	for _, result := range results {
		if !result.Skipped {
			t.Fatalf("%s must be skipped, got %+v", result.URL, result)
		}
	}
}

func TestSummarizePeers(t *testing.T) {
	results := []TrackerProbe{
		{URL: "http://a/announce", OK: true, Complete: 5, PeerAddresses: []PeerAddress{{IP: "1.1.1.1", Port: 1}}},
		{URL: "http://b/announce", OK: true, Complete: 3, PeerAddresses: []PeerAddress{{IP: "1.1.1.1", Port: 1}, {IP: "2.2.2.2", Port: 2}}},
		{URL: "http://c/announce", OK: false},
	}
	summary := SummarizePeers(results)
	if summary.UniquePeers != 2 {
		t.Fatalf("expected two unique peers, got %d", summary.UniquePeers)
	}
	if summary.AliveTrackers != 2 {
		t.Fatalf("expected two alive trackers, got %d", summary.AliveTrackers)
	}
	if summary.BestComplete != 5 {
		t.Fatalf("expected the best swarm of 5, got %d", summary.BestComplete)
	}
	for _, peer := range summary.Peers {
		if peer.IP == "1.1.1.1" && peer.TrackerNum != 2 {
			t.Fatalf("the shared peer must be reported by two trackers, got %d", peer.TrackerNum)
		}
	}
}

func TestDecodeBencodeValue(t *testing.T) {
	dict, err := decodeBencode([]byte("d3:cow3:moo4:spami4ee"))
	if err != nil {
		t.Fatal(err)
	}
	if string(dict["cow"].([]byte)) != "moo" {
		t.Fatalf("unexpected value: %v", dict)
	}
	if number, ok := dict["spam"].(int64); !ok || number != 4 {
		t.Fatalf("unexpected integer: %v", dict["spam"])
	}
}

func TestMagnetMetadataProviders(t *testing.T) {
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&xs=https%3A%2F%2Fexample.com%2Fmeta&as=http%3A%2F%2Fother.example%2Fmeta"
	providers := MagnetMetadataProviders(magnet)
	if len(providers) != 2 {
		t.Fatalf("expected two providers, got %v", providers)
	}
	if providers[0] != "https://example.com/meta" {
		t.Fatalf("unexpected provider: %v", providers)
	}
	if len(MagnetMetadataProviders("magnet:?xt=urn:btih:0123")) != 0 {
		t.Fatal("a magnet without metadata sources must not produce providers")
	}
}

// The metadata of a provider is only accepted when its hash matches.
func TestFetchMetadataVerifiesHash(t *testing.T) {
	allowLoopbackTarget(t)
	meta := buildTestMetainfo(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(meta)
	}))
	defer server.Close()

	correct := metainfo.HashBytes(mustInfoBytes(t, meta))
	got, results, err := FetchMetadataFromProviders(context.Background(), []string{server.URL}, correct)
	if err != nil {
		t.Fatalf("the matching metadata must be accepted: %v (%+v)", err, results)
	}
	if got == nil {
		t.Fatal("expected metadata")
	}

	wrong := metainfo.Hash{}
	wrong[0] = 0xFF
	if _, _, err := FetchMetadataFromProviders(context.Background(), []string{server.URL}, wrong); err == nil {
		t.Fatal("metadata with a wrong hash must be rejected")
	}
}

func TestFetchMetadataRejectsPrivateProvider(t *testing.T) {
	correct := metainfo.Hash{}
	if _, _, err := FetchMetadataFromProviders(context.Background(), []string{"http://127.0.0.1:9999/meta"}, correct); err == nil {
		t.Fatal("a provider pointing at the device must be rejected")
	}
}

func TestParseDhtBootstrapNodesRejectsPrivate(t *testing.T) {
	if _, err := ParseDhtBootstrapNodes(context.Background(), []string{"127.0.0.1:6881"}); err == nil {
		t.Fatal("a loopback bootstrap node must be rejected")
	}
	if _, err := ParseDhtBootstrapNodes(context.Background(), []string{"not-a-node"}); err == nil {
		t.Fatal("a malformed bootstrap node must be rejected")
	}
}

func TestParseDhtBootstrapNodesLimits(t *testing.T) {
	values := make([]string, DHTBootstrapLimit+1)
	for i := range values {
		values[i] = "203.0.113.1:6881"
	}
	if _, err := ParseDhtBootstrapNodes(context.Background(), values); err == nil {
		t.Fatal("too many bootstrap nodes must be rejected")
	}
}

func TestParseDhtBootstrapNodesAcceptsPublic(t *testing.T) {
	addrs, err := ParseDhtBootstrapNodes(context.Background(), []string{"203.0.113.1:6881"})
	if err != nil {
		t.Fatal(err)
	}
	if len(addrs) != 1 {
		t.Fatalf("expected one address, got %d", len(addrs))
	}
}

func TestAnnounceURLCarriesTheHash(t *testing.T) {
	hash := []byte("0123456789abcdefghij")
	built, err := announceURL("http://tracker.example.com/announce", hash)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(built)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Query().Get("info_hash") != string(hash) {
		t.Fatalf("the announce URL does not carry the hash: %s", built)
	}
}
