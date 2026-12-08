package fetcher

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/GopeedLab/gopeed/internal/controller"
	"github.com/GopeedLab/gopeed/pkg/base"
)

// Fetcher defines the interface for a download protocol.
// Each download task will have a corresponding Fetcher instance for the management of the download task
type Fetcher interface {
	Setup(ctl *controller.Controller)
	Resolve(req *base.Request) error
	Start() error
	// Patch modifies task-specific data based on the protocol.
	// For HTTP: can modify Request info (URL, headers, etc.)
	// For BT: can modify SelectFiles (via opts.SelectFiles)
	Patch(req *base.Request, opts *base.Options) error
	Pause() error
	Close() error

	// Stats returns both the durable protocol snapshot and transient runtime
	// telemetry. Downloader persists Snapshot and keeps Runtime in memory only.
	Stats() *Stats
	// Meta returns the meta information of the download.
	Meta() *FetcherMeta
	// Progress returns the progress of the download.
	Progress() Progress
	// Wait for the download to complete, this method will block until the download is done.
	Wait() error
}

// Stats separates protocol information that remains meaningful after a task
// stops from telemetry that is valid only while the fetcher is active.
// Protocols own both payload schemas; Downloader treats them as opaque values.
type Stats struct {
	Snapshot any `json:"snapshot"`
	Runtime  any `json:"runtime"`
}

type Uploader interface {
	Upload() error
	UploadedBytes() int64
	WaitUpload() error
}

type DownloadCounter interface {
	ReceivedBytes() int64
}

// FetcherMeta defines the meta information of a fetcher.
type FetcherMeta struct {
	Req  *base.Request  `json:"req"`
	Res  *base.Resource `json:"res"`
	Opts *base.Options  `json:"opts"`
}

// FolderPath return the folder path of the meta info.
func (m *FetcherMeta) FolderPath() string {
	// check if rename folder
	folder := m.Res.Name
	if m.Opts.Name != "" {
		folder = m.Opts.Name
	}
	return path.Join(m.Opts.Path, folder)
}

// SingleFilepath return the single file path of the meta info.
func (m *FetcherMeta) SingleFilepath() string {
	// check if rename file
	file := m.Res.Files[0]
	fileName := file.Name
	if m.Opts.Name != "" {
		fileName = m.Opts.Name
	}
	return path.Join(m.Opts.Path, file.Path, fileName)
}

// RootDirPath return the root dir path of the task file.
func (m *FetcherMeta) RootDirPath() string {
	if m.Res.Name != "" {
		return m.FolderPath()
	} else {
		return m.Opts.Path
	}
}

type FilterType int

const (
	// FilterTypeUrl url type, pattern is the scheme, e.g. http://github.com -> http
	FilterTypeUrl FilterType = iota
	// FilterTypeFile file type, pattern is the file extension name, e.g. test.torrent -> torrent
	FilterTypeFile
	// FilterTypeBase64 base64 data type, pattern is the data mime type, e.g. data:application/x-bittorrent;base64 -> application/x-bittorrent
	FilterTypeBase64
)

type SchemeFilter struct {
	Type    FilterType
	Pattern string
}

func (s *SchemeFilter) Match(uri string) bool {
	uriUpper := strings.ToUpper(uri)
	patternUpper := strings.ToUpper(s.Pattern)
	switch s.Type {
	case FilterTypeUrl:
		return strings.HasPrefix(uriUpper, patternUpper+":")
	case FilterTypeFile:
		// Strip query and fragment before matching so URLs like
		// https://example.com/video.m3u8?sign=abc still route by extension.
		clean := uri
		if idx := strings.IndexAny(clean, "?#"); idx >= 0 {
			clean = clean[:idx]
		}
		return strings.HasSuffix(strings.ToUpper(clean), "."+patternUpper)
	case FilterTypeBase64:
		return strings.HasPrefix(uriUpper, "DATA:"+patternUpper+";BASE64,")
	}
	return false
}

// FetcherManager manage and control the fetcher
type FetcherManager interface {
	// Name return the name of the protocol.
	Name() string
	// Filters registers the supported schemes.
	Filters() []*SchemeFilter
	// Build returns a new fetcher.
	Build() Fetcher
	// ParseName name displayed when the task is not yet resolved, parsed from the request URL
	ParseName(u string) string
	// AutoRename returns whether the fetcher need renaming the download file when has the same name file.
	AutoRename() bool

	// DefaultConfig returns the default configuration of the protocol.
	DefaultConfig() any
	// Store fetcher
	Store(fetcher Fetcher) (any, error)
	// Restore fetcher
	Restore() (v any, f func(meta *FetcherMeta, v any) Fetcher)
	// Close the fetcher manager, release resources.
	Close() error
}

// StatefulFetcherManager is an optional extension for protocols that keep
// shared client state outside individual task fetchers.
type StatefulFetcherManager interface {
	SetStateStore(store ProtocolStateStore)
}

// TrackerPeerLister is an optional extension for protocols that can list the
// peers the trackers report for a torrent.
type TrackerPeerLister interface {
	// ListTrackersPeers returns the peer addresses the trackers reported
	// for the info hash. An empty hash must not be accepted.
	ListTrackersPeers(ctx context.Context, rawConfig json.RawMessage, infoHash string) ([]PeerAddress, error)
}

// ProtocolSourceFinder is an optional extension for protocols that can look
// for alternative sources of a torrent.
//
// The endpoints are configured by the user, so nothing is queried unless the
// user set one up. The result is a list of candidates for the user to
// inspect. Nothing is downloaded automatically.
type ProtocolSourceFinder interface {
	// SearchSources looks for alternative sources. The raw protocol
	// configuration is handed over so the protocol can read its own search
	// endpoints.
	SearchSources(ctx context.Context, rawConfig json.RawMessage, request SourceSearchRequest) ([]SourceCandidate, error)
}

// SourceSearchRequest describes what to look for.
type SourceSearchRequest struct {
	// Query is the search term, normally the release name.
	Query string `json:"query"`
	// Size is the total size of the wanted torrent.
	Size int64 `json:"size"`
	// InfoHash is the info hash of the wanted torrent.
	InfoHash string `json:"infoHash"`
	// FileNames are the file names inside the wanted torrent.
	FileNames []string `json:"fileNames"`
	// Limit caps the number of candidates.
	Limit int `json:"limit"`
}

// SourceCandidate is one alternative source for a torrent.
type SourceCandidate struct {
	Name         string   `json:"name"`
	Size         int64    `json:"size"`
	Seeders      int      `json:"seeders"`
	Leechers     int      `json:"leechers"`
	InfoHash     string   `json:"infoHash,omitempty"`
	DownloadURL  string   `json:"downloadUrl"`
	MatchScore   int      `json:"matchScore"`
	MatchReasons []string `json:"matchReasons"`
	SameInfoHash bool     `json:"sameInfoHash"`
}

// PeerReachability is the result of a TCP probe against one peer address.
type PeerReachability struct {
	IP        string `json:"ip"`
	Port      int    `json:"port"`
	Reachable bool   `json:"reachable"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
}

// PeerReachabilityChecker is an optional extension for protocols that can
// check whether their peers are reachable.
type PeerReachabilityChecker interface {
	// CheckPeers probes the peer addresses and reports which of them
	// accept a connection.
	CheckPeers(ctx context.Context, peers []PeerAddress) ([]PeerReachability, error)
}

// PeerAddress is one peer address reported by a tracker.
type PeerAddress struct {
	IP   string `json:"ip"`
	Port int    `json:"port"`
}

// TrackerHealth is the result of asking one tracker about an info hash.
type TrackerHealth struct {
	URL        string `json:"url"`
	OK         bool   `json:"ok"`
	LatencyMs  int64  `json:"latencyMs"`
	Complete   int    `json:"complete"`
	Incomplete int    `json:"incomplete"`
	Peers      int    `json:"peers"`
	Error      string `json:"error,omitempty"`
	Skipped    bool   `json:"skipped,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// PeerAddresses are the peers this tracker reported. They are not part
	// of the JSON payload, the caller aggregates them.
	PeerAddresses []PeerAddress `json:"-"`
}

// TrackerHealthChecker is an optional extension for protocols that can ask
// their own trackers about a torrent.
//
// A health check must probe with a dummy info hash so the trackers learn
// nothing about what the user is downloading. A swarm check uses the real
// hash of a task the user already started.
//
// The raw protocol configuration is handed over so the protocol can pick the
// trackers it uses. This keeps the knowledge of the configuration layout
// inside the protocol package.
type TrackerHealthChecker interface {
	// ProbeTrackers asks the trackers about the info hash. An empty info
	// hash means a health check and must use a dummy hash.
	ProbeTrackers(ctx context.Context, rawConfig json.RawMessage, infoHash string) ([]TrackerHealth, error)
}

// ProtocolStateStore persists shared protocol state for a fetcher manager.
// Downloader provides the concrete storage backend, while the protocol decides
// when state should be loaded or flushed.
type ProtocolStateStore interface {
	Load(v any) (bool, error)
	Save(v any) error
	Delete() error
}

type DefaultFetcher struct {
	Ctl    *controller.Controller
	Meta   *FetcherMeta
	DoneCh chan error
}

func (f *DefaultFetcher) Setup(ctl *controller.Controller) (err error) {
	f.Ctl = ctl
	f.DoneCh = make(chan error, 1)
	return
}

func (f *DefaultFetcher) Wait() (err error) {
	return <-f.DoneCh
}

// Progress is a map of the progress of each file in the torrent.
type Progress []int64

// TotalDownloaded returns the total downloaded bytes.
func (p Progress) TotalDownloaded() int64 {
	total := int64(0)
	for _, d := range p {
		total += d
	}
	return total
}
