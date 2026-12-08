package bt

import (
	"testing"
)

// A tracker that answers with the compact IPv4 form.
func TestDecodeCompactPeersIPv4(t *testing.T) {
	raw := []byte{112, 96, 213, 221, 0x1A, 0xE1}
	peers := decodePeers(raw)
	if len(peers) != 1 {
		t.Fatalf("expected one peer, got %v", peers)
	}
	if peers[0].IP != "112.96.213.221" || peers[0].Port != 6881 {
		t.Fatalf("unexpected peer: %+v", peers[0])
	}
}

// Some trackers put IPv6 entries into the peers field. They must not be
// read as IPv4 addresses.
func TestDecodeCompactPeersIPv6InPeersField(t *testing.T) {
	raw := make([]byte, 18)
	// ::ffff:112.96.213.221
	raw[10] = 0xff
	raw[11] = 0xff
	copy(raw[12:], []byte{112, 96, 213, 221})
	raw[16] = 0x1A
	raw[17] = 0xE1

	peers := decodePeers(raw)
	if len(peers) != 1 {
		t.Fatalf("expected one peer, got %v", peers)
	}
	if peers[0].IP != "112.96.213.221" || peers[0].Port != 6881 {
		t.Fatalf("unexpected peer: %+v", peers[0])
	}
}

// The peers6 field is always IPv6, sixteen address bytes plus two port bytes.
func TestDecodeCompactPeers6(t *testing.T) {
	raw := make([]byte, 18)
	copy(raw, []byte{0x24, 0x08, 0x89, 0x56, 0x14, 0x10, 0x91, 0x02,
		0x91, 0x80, 0x2b, 0x52, 0x8a, 0x7f, 0x1a, 0xe1})
	raw[16] = 0x1A
	raw[17] = 0xE1

	peers := decodeCompactPeers6(raw)
	if len(peers) != 1 {
		t.Fatalf("expected one peer, got %v", peers)
	}
	if peers[0].Port != 6881 {
		t.Fatalf("unexpected port: %+v", peers[0])
	}
	if peers[0].IP != "2408:8956:1410:9102:9180:2b52:8a7f:1ae1" {
		t.Fatalf("unexpected address: %+v", peers[0])
	}
}

// The placeholder addresses some trackers report must be dropped.
func TestIsRoutablePeer(t *testing.T) {
	bad := []PeerAddress{
		{IP: "255.255.255.255", Port: 6881},
		{IP: "0.0.0.0", Port: 6881},
		{IP: "127.0.0.1", Port: 6881},
		{IP: "224.0.0.1", Port: 6881},
		{IP: "112.96.213.221", Port: 0},
		{IP: "", Port: 6881},
	}
	for _, peer := range bad {
		if isRoutablePeer(peer) {
			t.Fatalf("%+v must be rejected", peer)
		}
	}
	if !isRoutablePeer(PeerAddress{IP: "112.96.213.221", Port: 6881}) {
		t.Fatal("a normal peer must be accepted")
	}
}
