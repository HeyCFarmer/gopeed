package bt

import (
	"context"
	"strings"
	"testing"

	"github.com/GopeedLab/gopeed/internal/fetcher"
)

func TestParseTorznab(t *testing.T) {
	feed := `<?xml version="1.0"?><rss version="2.0"><channel>
	<item>
		<title>Some.Movie.2020.1080p.GROUP</title>
		<link>http://tracker.example.com/torrent/1</link>
		<enclosure url="http://tracker.example.com/1.torrent" type="application/x-bittorrent" length="1234567890"/>
		<attr name="size" value="1234567890"/>
		<attr name="seeders" value="42"/>
		<attr name="peers" value="7"/>
		<attr name="infohash" value="AABBCCDDEEFF00112233445566778899AABBCCDD"/>
	</item>
	</channel></rss>`
	candidates, err := parseTorznab([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 {
		t.Fatalf("expected one candidate, got %d", len(candidates))
	}
	candidate := candidates[0]
	if candidate.Name != "Some.Movie.2020.1080p.GROUP" {
		t.Fatalf("unexpected name: %+v", candidate)
	}
	if candidate.Size != 1234567890 || candidate.Seeders != 42 || candidate.Leechers != 7 {
		t.Fatalf("unexpected counts: %+v", candidate)
	}
	if candidate.InfoHash != "aabbccddeeff00112233445566778899aabbccdd" {
		t.Fatalf("unexpected info hash: %+v", candidate)
	}
	if candidate.DownloadURL != "http://tracker.example.com/1.torrent" {
		t.Fatalf("unexpected download url: %+v", candidate)
	}
}

func TestScoreCandidate(t *testing.T) {
	request := fetcher.SourceSearchRequest{
		Query:    "Some.Movie.2020.1080p.GROUP",
		Size:     1000,
		InfoHash: "aabbccddeeff00112233445566778899aabbccdd",
	}

	// The same torrent must score the highest.
	same := fetcher.SourceCandidate{
		Name:     "Some.Movie.2020.1080p.GROUP",
		Size:     1000,
		InfoHash: "aabbccddeeff00112233445566778899aabbccdd",
	}
	scoreCandidate(&same, request)
	if !same.SameInfoHash || same.MatchScore != 100 {
		t.Fatalf("the same torrent must score 100: %+v", same)
	}

	// A copy of the same size and name is a good match.
	close := fetcher.SourceCandidate{Name: "Some.Movie.2020.1080p.GROUP", Size: 1000}
	scoreCandidate(&close, request)
	if close.MatchScore < 70 {
		t.Fatalf("an identical copy must score high: %+v", close)
	}

	// A different release is not a substitute, even with a similar name.
	different := fetcher.SourceCandidate{Name: "Some.Movie.2020.720p.OTHERGROUP", Size: 900}
	scoreCandidate(&different, request)
	if different.MatchScore >= close.MatchScore {
		t.Fatalf("a different release must score lower: %+v vs %+v", different, close)
	}

	// An unrelated release must score low.
	unrelated := fetcher.SourceCandidate{Name: "Completely.Different.Show.S01E01", Size: 100}
	scoreCandidate(&unrelated, request)
	if unrelated.MatchScore >= 30 {
		t.Fatalf("an unrelated release must score low: %+v", unrelated)
	}
}

func TestNormalizeReleaseName(t *testing.T) {
	if got := normalizeReleaseName("【高清影视之家发布】Some.Movie.2020.1080p"); got != "some movie 2020 1080p" {
		t.Fatalf("unexpected name: %q", got)
	}
	if got := normalizeReleaseName("[Group] Some.Movie_2020"); got != "some movie 2020" {
		t.Fatalf("unexpected name: %q", got)
	}
}

func TestSharedTags(t *testing.T) {
	if shared := sharedTags("some movie 2020 1080p group", "other movie 2020 1080p group"); shared != 4 {
		t.Fatalf("expected four shared tags, got %d", shared)
	}
}

func TestCheckPeerRejectsPrivateAddress(t *testing.T) {
	// A tracker must not be able to make the client probe the device
	// itself or a service on the local network.
	results := CheckPeers(context.Background(), []PeerAddress{
		{IP: "127.0.0.1", Port: 22},
		{IP: "192.168.1.1", Port: 22},
	}, 0)
	if len(results) != 2 {
		t.Fatalf("expected two results, got %d", len(results))
	}
	for _, result := range results {
		if result.Reachable {
			t.Fatalf("%s must not be probed", result.IP)
		}
		if !strings.Contains(result.Error, "private") && !strings.Contains(result.Error, "local") {
			t.Fatalf("unexpected error for %s: %q", result.IP, result.Error)
		}
	}
}
