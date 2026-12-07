package model

import (
	"errors"
	"net"
	"strings"

	"github.com/GopeedLab/gopeed/pkg/base"
	enginewebview "github.com/GopeedLab/gopeed/pkg/download/engine/webview"
	"io/fs"
)

type Storage string

const (
	StorageMem  Storage = "mem"
	StorageBolt Storage = "bolt"
)

type StartConfig struct {
	Network           string                      `json:"network"`
	Address           string                      `json:"address"`
	ApiEnable         *bool                       `json:"apiEnable,omitempty"`
	MCPEnable         bool                        `json:"mcpEnable"`
	RefreshInterval   int                         `json:"refreshInterval"`
	Storage           Storage                     `json:"storage"`
	StorageDir        string                      `json:"storageDir"`
	TempDir           string                      `json:"tempDir"`
	WhiteDownloadDirs []string                    `json:"whiteDownloadDirs"`
	ApiToken          string                      `json:"apiToken"`
	DownloadConfig    *base.DownloaderStoreConfig `json:"downloadConfig"`
	WebViewRPCConfig  *enginewebview.RPCConfig    `json:"webViewRpcConfig,omitempty"`

	// AllowAnonymous skips the requirement that a non-loopback listener has
	// authentication. It must only be set when the operator understands that
	// every host on the network gets full access to the downloader.
	AllowAnonymous bool `json:"allowAnonymous,omitempty"`

	// CORSOrigins lists the browser origins that may call the API from
	// another origin. A same-origin request is always allowed, every other
	// origin is rejected unless it is listed here.
	CORSOrigins []string `json:"corsOrigins,omitempty"`
	// AllowedHosts lists the extra host names a request may use. Host names
	// that are IP literals or loopback names are always accepted.
	AllowedHosts []string `json:"allowedHosts,omitempty"`

	ProductionMode  bool
	NativeMode      bool
	WebViewProvider enginewebview.Provider `json:"-"`

	WebEnable bool
	WebFS     fs.FS
	WebAuth   *WebAuth
}

func (cfg *StartConfig) APIEnabled() bool {
	if cfg == nil || cfg.WebEnable {
		return true
	}
	// Preserve the behavior of existing CLI and library callers. Native
	// Flutter explicitly sends false when it wants an in-process-only runtime.
	return cfg.ApiEnable == nil || *cfg.ApiEnable
}

func (cfg *StartConfig) Validate() error {
	if cfg == nil {
		return nil
	}
	if cfg.WebEnable && cfg.ApiToken != "" &&
		(cfg.WebAuth == nil || cfg.WebAuth.Username == "" || cfg.WebAuth.Password == "") {
		return errors.New("web authentication username and password are required when API token is enabled for the web server")
	}
	// A listener that is reachable from the network must not be anonymous.
	// Without a token or a password every host on the network could read the
	// task list and rewrite the configuration.
	if cfg.Network != "unix" && !IsLoopbackAddress(cfg.Address) && !cfg.AllowAnonymous {
		if cfg.ApiToken == "" && (cfg.WebAuth == nil || cfg.WebAuth.Username == "" || cfg.WebAuth.Password == "") {
			return errors.New("an API token or web authentication is required when the server listens on a non-loopback address, " +
				"bind to 127.0.0.1 instead or configure a password")
		}
	}
	return nil
}

// IsLoopbackHost reports whether the given host part of an address is a
// loopback address. An empty host means "all interfaces" and is not
// loopback.
func IsLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

// IsLoopbackAddress reports whether a "host:port" listen address only accepts
// connections from the local machine. An empty address means the default from
// Init, which is a loopback address.
func IsLoopbackAddress(address string) bool {
	if strings.TrimSpace(address) == "" {
		return true
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	return IsLoopbackHost(host)
}

func (cfg *StartConfig) Init() *StartConfig {
	if cfg.Network == "" {
		cfg.Network = "tcp"
	}
	if cfg.Address == "" {
		cfg.Address = "127.0.0.1:0"
	}
	if cfg.RefreshInterval == 0 {
		cfg.RefreshInterval = 350
	}
	if cfg.Storage == "" {
		cfg.Storage = StorageBolt
	}
	if cfg.StorageDir == "" {
		cfg.StorageDir = "./"
	}
	return cfg
}

type WebAuth struct {
	Username string
	Password string
}

// APIServerState describes the listener that is actually running. The
// persisted APIServerConfig remains the desired state.
type APIServerState struct {
	Enabled      bool   `json:"enabled"`
	MCPEnabled   bool   `json:"mcpEnabled"`
	Running      bool   `json:"running"`
	Network      string `json:"network"`
	Address      string `json:"address"`
	RunningPort  int    `json:"runningPort"`
	PendingApply bool   `json:"pendingApply"`
	LastError    string `json:"lastError"`
}

type APIServerOperationResult struct {
	State *APIServerState `json:"state"`
	Error string          `json:"error"`
}
