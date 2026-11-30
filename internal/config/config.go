// Package config loads the effective AISAI server configuration.
//
// Precedence, lowest to highest: built-in defaults, config file, environment
// variables, command-line flags. Flags are applied by the caller after Load
// returns.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Default locations and values.
const (
	// DefaultChatModel is the default chat and detection model.
	//
	// It is deliberately a small one: the app is expected to run on an
	// 8GB laptop, where a 9GB model cannot be loaded at all. qwen3.5:4b
	// is 3.3GB on disk and still has tools, thinking and a 256K context.
	DefaultChatModel = "qwen3.5:4b"
	// DefaultEmbedModel is the default embedding model.
	DefaultEmbedModel = "embeddinggemma"
	// DefaultNumCtx is the default context window.
	DefaultNumCtx = 8192
	// DefaultScanWorkers is the default number of parallel scan workers.
	DefaultScanWorkers = 4
	// DefaultKeepAlive is how long Ollama keeps a model in memory after
	// the last request that used it.
	DefaultKeepAlive = "3m"
	defaultOllamaURL = "http://localhost:11434"
)

// Config is the effective server configuration.
type Config struct {
	// Workspace is the root directory for audit workspaces, indexes and caches.
	Workspace string `json:"workspace"`

	// Offline restricts the application to local audits and snapshots.
	Offline bool `json:"offline,omitempty"`
	// OfflineOllama explicitly permits model calls to a loopback Ollama daemon.
	OfflineOllama bool `json:"offlineOllama,omitempty"`

	// DisableLLM turns off all LLM-backed features (scan + chat). The legacy
	// app exposed this as DISABLE_LLM; it is honoured for compatibility.
	DisableLLM bool `json:"disableLlm"`

	// OllamaURLs are candidate Ollama endpoints, tried in order.
	OllamaURLs []string `json:"ollamaUrls"`

	ChatModel   string `json:"chatModel"`
	EmbedModel  string `json:"embedModel"`
	ScanModel   string `json:"scanModel"`
	NumCtx      int    `json:"numCtx"`
	ScanWorkers int    `json:"scanWorkers"`

	// WebSearch lets the chat model search the web and read pages. Off by
	// default: what it searches for leaves the machine.
	WebSearch bool `json:"webSearch,omitempty"`

	// KeepAlive is how long Ollama keeps a model resident in memory after
	// the last request that used it. The default is three minutes: long
	// enough to keep a model warm through one scan, short enough to give
	// the memory back on a machine with 8GB of it.
	KeepAlive string `json:"keepAlive,omitempty"`

	// path records where the configuration was loaded from, so that a
	// change made in the app can be written back to the same file.
	path string

	// ProviderKind selects the LLM backend: "ollama" (the default), or an
	// OpenAI-compatible server: "vllm", "llamacpp", "lmstudio" or "openai".
	// The OpenAI-compatible kinds use BYOKBaseURL and BYOKModel; a local
	// server needs no API key.
	ProviderKind string `json:"providerKind,omitempty"`

	// BYOK (bring your own key) optional OpenAI-compatible provider.
	BYOKBaseURL string `json:"byokBaseUrl,omitempty"`
	BYOKModel   string `json:"byokModel,omitempty"`
	BYOKAPIKey  string `json:"-"` // never serialized

	// Advisory layer.
	AdvisoryOffline bool   `json:"advisoryOffline"`
	OSVDBPath       string `json:"osvDbPath,omitempty"`
	// Optional local advisory risk snapshots. They are only read from disk.
	EPSSSnapshot string `json:"epssSnapshot,omitempty"`
	KEVSnapshot  string `json:"kevSnapshot,omitempty"`

	// NVDEnabled looks up CVSS vectors and CWE lists for CVEs the advisory
	// sources lack. Off by default: each CVE identifier is sent to NVD. It
	// never runs in offline mode.
	NVDEnabled bool `json:"nvdEnabled,omitempty"`
	// NVDAPIKey raises NVD's rate limit. It is kept in memory only: the
	// desktop app stores it in the keychain and passes it back through
	// AISAI_NVD_API_KEY at launch.
	NVDAPIKey string `json:"-"`

	// AutoCheckLocal runs the advisory check of a local project when the
	// project is opened. Off by default: the check sends the locked package
	// names and versions to the advisory source. Offline mode never sends.
	AutoCheckLocal bool `json:"autoCheckLocal,omitempty"`
	// RecheckEvery is how often stored audits are checked again in the
	// background, as a Go duration such as "24h". Empty turns it off, which
	// is the default: a scheduled check queries the advisory source.
	RecheckEvery string `json:"recheckEvery,omitempty"`

	// SocketPath is the Unix socket / named pipe to listen on.
	SocketPath string `json:"socketPath,omitempty"`
}

// Default returns the built-in defaults.
func Default() *Config {
	return &Config{
		Workspace:   defaultWorkspace(),
		OllamaURLs:  []string{defaultOllamaURL},
		ChatModel:   DefaultChatModel,
		EmbedModel:  DefaultEmbedModel,
		ScanModel:   DefaultChatModel,
		NumCtx:      DefaultNumCtx,
		ScanWorkers: DefaultScanWorkers,
		KeepAlive:   DefaultKeepAlive,
	}
}

// defaultWorkspace picks a per-user data directory that works on macOS,
// Linux and Windows.
func defaultWorkspace() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "AISAI")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".aisai")
	}
	return filepath.Join(os.TempDir(), "aisai")
}

// DefaultConfigPath is where the config file is read from when no explicit
// path is given.
func DefaultConfigPath() string {
	if p := os.Getenv("AISAI_CONFIG"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "AISAI", "config.json")
}

// Load reads the config file (if it exists) and applies environment overrides.
// A missing config file is not an error.
func Load(path string) (*Config, error) {
	cfg := Default()

	if path == "" {
		path = DefaultConfigPath()
	}
	if path != "" {
		if err := cfg.loadFile(path); err != nil {
			return nil, err
		}
		cfg.path = path
	}

	cfg.applyEnv()
	if value := os.Getenv("AISAI_OFFLINE"); value != "" {
		offline, err := strconv.ParseBool(value)
		if err != nil {
			return nil, errors.New("AISAI_OFFLINE must be true or false")
		}
		cfg.Offline = offline
	}
	if value := os.Getenv("AISAI_OFFLINE_OLLAMA"); value != "" {
		local, err := strconv.ParseBool(value)
		if err != nil {
			return nil, errors.New("AISAI_OFFLINE_OLLAMA must be true or false")
		}
		cfg.OfflineOllama = local
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LLMEnabled reports whether model-backed features are available.
func (c *Config) LLMEnabled() bool { return !c.DisableLLM && (!c.Offline || c.OfflineOllama) }

// OfflineOllamaEnabled reports whether the offline profile permits local models.
func (c *Config) OfflineOllamaEnabled() bool { return c.Offline && c.OfflineOllama && !c.DisableLLM }

// AdvisoryDBPath selects the configured snapshot or the default offline path.
// The default remains a local-only source even when the directory is missing.
func (c *Config) AdvisoryDBPath() string {
	if c.OSVDBPath == "" && c.Offline {
		return filepath.Join(c.Workspace, "osv-db")
	}
	return c.OSVDBPath
}

func (c *Config) loadFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read config %s: %w", path, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	return nil
}

// applyEnv overlays environment variables. Several legacy names are honoured
// so existing AISAI setups keep working.
func (c *Config) applyEnv() {
	if v := os.Getenv("AISAI_WORKSPACE"); v != "" {
		c.Workspace = v
	}
	if v := os.Getenv("AISAI_OLLAMA_URLS"); v != "" {
		c.OllamaURLs = splitCSV(v)
	} else if v := os.Getenv("AISAI_OLLAMA_URL"); v != "" {
		c.OllamaURLs = []string{v}
	} else if v := os.Getenv("OLLAMA_BASE_URL"); v != "" {
		c.OllamaURLs = []string{v}
	} else if v := os.Getenv("OLLAMA_URL"); v != "" {
		c.OllamaURLs = []string{v}
	}

	if v := os.Getenv("AISAI_CHAT_MODEL"); v != "" {
		c.ChatModel = v
	} else if v := os.Getenv("OLLAMA_PRIMARY_MODEL"); v != "" {
		c.ChatModel = v
	}
	if v := os.Getenv("AISAI_SCAN_MODEL"); v != "" {
		c.ScanModel = v
	}
	if v := os.Getenv("AISAI_EMBED_MODEL"); v != "" {
		c.EmbedModel = v
	}
	if v := os.Getenv("AISAI_NUM_CTX"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.NumCtx = n
		}
	}
	if v := os.Getenv("AISAI_SCAN_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.ScanWorkers = n
		}
	}
	if v := os.Getenv("AISAI_KEEP_ALIVE"); v != "" {
		c.KeepAlive = v
	}
	if v := os.Getenv("DISABLE_LLM"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.DisableLLM = b
		} else if strings.EqualFold(v, "1") || strings.EqualFold(v, "yes") {
			c.DisableLLM = true
		}
	}
	if v := os.Getenv("AISAI_BYOK_BASE_URL"); v != "" {
		c.BYOKBaseURL = v
	}
	if v := os.Getenv("AISAI_BYOK_MODEL"); v != "" {
		c.BYOKModel = v
	}
	if v := os.Getenv("AISAI_BYOK_API_KEY"); v != "" {
		c.BYOKAPIKey = v
	}
	if v := os.Getenv("AISAI_ADVISORY_OFFLINE"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.AdvisoryOffline = b
		}
	}
	if v := os.Getenv("AISAI_OSV_DB"); v != "" {
		c.OSVDBPath = v
	}
	if v := os.Getenv("AISAI_EPSS_SNAPSHOT"); v != "" {
		c.EPSSSnapshot = v
	}
	if v := os.Getenv("AISAI_KEV_SNAPSHOT"); v != "" {
		c.KEVSnapshot = v
	}

	if v := os.Getenv("AISAI_NVD_API_KEY"); v != "" {
		c.NVDAPIKey = v
	}
	if v := os.Getenv("AISAI_AUTO_CHECK_LOCAL"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.AutoCheckLocal = b
		}
	}
	if v := os.Getenv("AISAI_RECHECK_EVERY"); v != "" {
		c.RecheckEvery = v
	}
	if v := os.Getenv("AISAI_SOCKET"); v != "" {
		c.SocketPath = v
	}
}

func (c *Config) validate() error {
	if c.Workspace == "" {
		return fmt.Errorf("workspace must not be empty")
	}
	if c.NumCtx <= 0 {
		return fmt.Errorf("numCtx must be positive, got %d", c.NumCtx)
	}
	if c.ScanWorkers <= 0 {
		c.ScanWorkers = DefaultScanWorkers
	}
	if len(c.OllamaURLs) == 0 {
		c.OllamaURLs = []string{defaultOllamaURL}
	}
	if c.ChatModel == "" {
		c.ChatModel = DefaultChatModel
	}
	if c.ScanModel == "" {
		c.ScanModel = c.ChatModel
	}
	if c.EmbedModel == "" {
		c.EmbedModel = DefaultEmbedModel
	}
	if c.KeepAlive == "" {
		c.KeepAlive = DefaultKeepAlive
	}
	return nil
}

// Path returns the file the configuration was loaded from, or "" when it
// was built from defaults and the environment.
func (c *Config) Path() string { return c.path }

// Save writes the configuration back to the file it was loaded from.
//
// The API key is never written: it is marked "json:-\" on the struct, so
// it cannot reach the file even when it is set in the environment.
//
// The file is written through a temporary file and renamed, so a crash
// halfway through cannot leave a truncated configuration behind.
func (c *Config) Save() error {
	if c.path == "" {
		return errors.New("config: no configuration file to save to")
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("config: create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return fmt.Errorf("config: create temporary file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("config: write %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: close %s: %w", tmpName, err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return fmt.Errorf("config: chmod %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, c.path); err != nil {
		return fmt.Errorf("config: replace %s: %w", c.path, err)
	}
	return nil
}

// SplitCSV splits a comma-separated list, trimming spaces and dropping empties.
func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// EnsureWorkspace creates the workspace directory if needed.
func (c *Config) EnsureWorkspace() error {
	return os.MkdirAll(c.Workspace, 0o755)
}

// Redacted returns a copy safe to send to a client: the API key is removed.
func (c *Config) Redacted() *Config {
	cp := *c
	cp.BYOKAPIKey = ""
	cp.NVDAPIKey = ""
	cp.OllamaURLs = append([]string(nil), c.OllamaURLs...)
	return &cp
}
