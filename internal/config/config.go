// Package config loads and persists the portable agent configuration.
//
// The config file lives next to the executable (portable mode). If that
// directory is not writable, %LOCALAPPDATA%\WinMCP is used instead.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"winmcp/internal/buildinfo"
)

const FileName = "winmcp-agent.json"

// Config is the on-disk configuration.
type Config struct {
	// SiteName is a free-text label (customer / store / till number) shown to the AI client.
	SiteName string `json:"site_name"`
	// Port the MCP server listens on.
	Port int `json:"port"`
	// ListenIP overrides NetBird auto-detection. Leave empty to auto-detect.
	ListenIP string `json:"listen_ip"`
	// Token is the bearer token clients must send.
	Token string `json:"token"`
	// AllowedNetworks restricts which source addresses may connect (CIDR).
	AllowedNetworks []string `json:"allowed_networks"`
	// LocalTunnel also listens on 127.0.0.1, so the agent stays reachable
	// through a RustDesk TCP tunnel while NetBird is down.
	LocalTunnel bool `json:"local_tunnel"`

	AllowExec       bool `json:"allow_exec"`       // run_powershell / run_cmd
	AllowModify     bool `json:"allow_modify"`     // kill process, service control, write file
	AllowScreenshot bool `json:"allow_screenshot"` // take_screenshot
	ReadOnly        bool `json:"read_only"`        // master switch: only read tools

	MaxExecTimeoutSec int `json:"max_exec_timeout_seconds"`
	MaxOutputKB       int `json:"max_output_kb"`
	LogRetentionDays  int `json:"log_retention_days"`
}

// Defaults returns a config with safe, useful defaults.
func Defaults() Config {
	return Config{
		Port:              8765,
		AllowedNetworks:   []string{"100.64.0.0/10"}, // NetBird / CGNAT range
		LocalTunnel:       true,
		AllowExec:         true,
		AllowModify:       true,
		AllowScreenshot:   true,
		MaxExecTimeoutSec: 600,
		MaxOutputKB:       512,
		LogRetentionDays:  30,
	}
}

// Store wraps a Config with its file path and a lock.
type Store struct {
	mu      sync.RWMutex
	cfg     Config
	path    string
	dir     string
	modTime time.Time
}

// DataDir returns the directory used for config and logs.
func DataDir() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		if writable(dir) {
			return dir, nil
		}
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", errors.New("cannot determine a writable data directory")
	}
	dir := filepath.Join(base, "WinMCP")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".wtest-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

// Load reads the config at path (or the default location when path is empty),
// creating it with defaults and a fresh token if it doesn't exist.
func Load(path string) (*Store, error) {
	if path == "" {
		dir, err := DataDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(dir, FileName)
	}
	s := &Store{path: path, dir: filepath.Dir(path), cfg: Defaults()}

	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &s.cfg); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
		// first run: written below
	default:
		return nil, err
	}

	changed := errors.Is(err, os.ErrNotExist)
	if s.cfg.Token == "" {
		if buildinfo.DefaultToken != "" {
			s.cfg.Token = buildinfo.DefaultToken
		} else {
			s.cfg.Token = NewToken()
		}
		changed = true
	}
	if err := s.cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	if changed {
		if err := s.save(); err != nil {
			return nil, err
		}
	} else if st, err := os.Stat(path); err == nil {
		s.modTime = st.ModTime()
	}
	return s, nil
}

// Validate checks the config for obvious mistakes.
func (c *Config) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("port %d out of range", c.Port)
	}
	if len(c.Token) < 16 {
		return errors.New("token must be at least 16 characters")
	}
	if c.ListenIP != "" {
		if _, err := netip.ParseAddr(c.ListenIP); err != nil {
			return fmt.Errorf("listen_ip: %w", err)
		}
	}
	if len(c.AllowedNetworks) == 0 {
		return errors.New("allowed_networks must not be empty")
	}
	for _, n := range c.AllowedNetworks {
		if _, err := netip.ParsePrefix(n); err != nil {
			return fmt.Errorf("allowed_networks %q: %w", n, err)
		}
	}
	if c.MaxExecTimeoutSec <= 0 {
		c.MaxExecTimeoutSec = 600
	}
	if c.MaxOutputKB <= 0 {
		c.MaxOutputKB = 512
	}
	if c.LogRetentionDays <= 0 {
		c.LogRetentionDays = 30
	}
	return nil
}

// NewToken returns a random URL-safe token.
func NewToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Get returns a copy of the current config.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.cfg
	c.AllowedNetworks = append([]string(nil), s.cfg.AllowedNetworks...)
	return c
}

// Update applies fn to the config and persists it.
func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.cfg)
	return s.save()
}

func (s *Store) save() error {
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	if st, err := os.Stat(s.path); err == nil {
		s.modTime = st.ModTime()
	}
	return nil
}

// ReloadIfChanged re-reads the file when its modification time changed
// (e.g. a technician edited it in Notepad). Invalid files are rejected and
// the previous config is kept.
func (s *Store) ReloadIfChanged() (bool, error) {
	st, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}
	s.mu.RLock()
	same := st.ModTime().Equal(s.modTime)
	s.mu.RUnlock()
	if same {
		return false, nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return false, err
	}
	next := Defaults()
	if err := json.Unmarshal(data, &next); err != nil {
		s.markSeen(st.ModTime())
		return false, fmt.Errorf("parse %s: %w", s.path, err)
	}
	if err := next.Validate(); err != nil {
		s.markSeen(st.ModTime())
		return false, err
	}
	s.mu.Lock()
	s.cfg = next
	s.modTime = st.ModTime()
	s.mu.Unlock()
	return true, nil
}

func (s *Store) markSeen(t time.Time) {
	s.mu.Lock()
	s.modTime = t
	s.mu.Unlock()
}

// Path returns the config file path.
func (s *Store) Path() string { return s.path }

// Dir returns the data directory (config + logs).
func (s *Store) Dir() string { return s.dir }
