package bt

import (
	"bytes"
	"sort"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

// bencodeValue encodes a value in the bencode format. Only the types the
// tests need are supported.
func bencodeValue(value any) []byte {
	var out bytes.Buffer
	switch typed := value.(type) {
	case int:
		out.WriteString("i")
		out.WriteString(itoa(typed))
		out.WriteString("e")
	case int64:
		out.WriteString("i")
		out.WriteString(itoa(int(typed)))
		out.WriteString("e")
	case string:
		out.WriteString(itoa(len(typed)))
		out.WriteString(":")
		out.WriteString(typed)
	case []byte:
		out.WriteString(itoa(len(typed)))
		out.WriteString(":")
		out.Write(typed)
	case []any:
		out.WriteString("l")
		for _, item := range typed {
			out.Write(bencodeValue(item))
		}
		out.WriteString("e")
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteString("d")
		for _, key := range keys {
			out.Write(bencodeValue(key))
			out.Write(bencodeValue(typed[key]))
		}
		out.WriteString("e")
	default:
		panic("unsupported bencode type")
	}
	return out.Bytes()
}

// buildTestMetainfo returns the bytes of a small torrent file.
func buildTestMetainfo(t *testing.T) []byte {
	t.Helper()
	piece := make([]byte, 20)
	info := map[string]any{
		"name":         "test",
		"piece length": int64(16384),
		"pieces":       piece,
		"length":       int64(16384),
	}
	torrent := map[string]any{
		"announce": "http://tracker.example.com/announce",
		"info":     info,
	}
	return bencodeValue(torrent)
}

// mustInfoBytes loads the metainfo and returns its info bytes.
func mustInfoBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	meta, err := metainfo.Load(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.InfoBytes) == 0 {
		t.Fatal("the loader did not keep the info bytes")
	}
	return meta.InfoBytes
}
