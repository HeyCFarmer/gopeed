package model

// PeerReachabilityReq asks whether the peers of a task can be reached.
type PeerReachabilityReq struct {
	// TaskID selects the task whose swarm is probed.
	TaskID string `json:"taskId"`
	// IP and Port select a single peer instead of the whole swarm.
	IP   string `json:"ip"`
	Port int    `json:"port"`
}

// PeerReachabilityEntry is the result for one peer address.
type PeerReachabilityEntry struct {
	IP        string `json:"ip"`
	Port      int    `json:"port"`
	Reachable bool   `json:"reachable"`
	LatencyMs int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
}

// PeerReachabilityResp reports which peers of a task answered.
type PeerReachabilityResp struct {
	Peers []PeerReachabilityEntry `json:"peers"`
	// Reachable counts the peers that accepted a connection.
	Reachable int `json:"reachable"`
	// Total counts the peers that were probed.
	Total int `json:"total"`
}

// SourceSearchReq asks for alternative sources of a torrent.
type SourceSearchReq struct {
	// TaskID selects the task. Its release name, size and file names are
	// used to search and to rate the results.
	TaskID string `json:"taskId"`
	// Query overrides the search term.
	Query string `json:"query"`
	// Limit caps the number of candidates.
	Limit int `json:"limit"`
}

// SourceCandidate is one alternative source.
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

// SourceSearchResp is the result of an alternative source search.
type SourceSearchResp struct {
	Candidates []SourceCandidate `json:"candidates"`
	// Query is the term that was searched for.
	Query string `json:"query"`
	// Matched counts the candidates that look like the wanted torrent.
	Matched int `json:"matched"`
}
