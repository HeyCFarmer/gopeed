package model

// TrackerHealthReq asks the trackers of a protocol about a torrent.
//
// An empty info hash runs a health check. The protocol then probes with a
// dummy hash so the trackers learn nothing about what the user is
// downloading. A real info hash is only accepted for a task that already
// exists.
type TrackerHealthReq struct {
	// InfoHash is the hex encoded info hash of an existing task. It is
	// optional and only used for the read only swarm view.
	InfoHash string `json:"infoHash"`
	// TaskID selects the task whose info hash is used. It is an
	// alternative to passing the hash directly.
	TaskID string `json:"taskId"`
}

// TrackerHealthEntry is the result for one tracker.
type TrackerHealthEntry struct {
	URL        string `json:"url"`
	OK         bool   `json:"ok"`
	LatencyMs  int64  `json:"latencyMs"`
	Complete   int    `json:"complete"`
	Incomplete int    `json:"incomplete"`
	Peers      int    `json:"peers"`
	Error      string `json:"error,omitempty"`
	Skipped    bool   `json:"skipped,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// TrackerPeerInfo is one unique peer and the trackers that reported it.
type TrackerPeerInfo struct {
	IP         string   `json:"ip"`
	Port       int      `json:"port"`
	TrackerNum int      `json:"trackerNum"`
	Trackers   []string `json:"trackers"`
}

// TrackerHealthResp is the result of a tracker probe run.
type TrackerHealthResp struct {
	Trackers []TrackerHealthEntry `json:"trackers"`
	// Summary aggregates the probe results.
	AliveTrackers  int               `json:"aliveTrackers"`
	ProbedTrackers int               `json:"probedTrackers"`
	BestComplete   int               `json:"bestComplete"`
	BestIncomplete int               `json:"bestIncomplete"`
	UniquePeers    int               `json:"uniquePeers"`
	Peers          []TrackerPeerInfo `json:"peers"`
	// HealthyTrackers lists the trackers that answered, in the format the
	// "custom trackers" setting expects.
	HealthyTrackers []string `json:"healthyTrackers"`
}
