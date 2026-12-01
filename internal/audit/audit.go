// Package audit records every remote tool call to daily JSON-lines files
// and keeps a small in-memory history for the tray UI.
package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Entry is one audited tool call.
type Entry struct {
	Time       time.Time `json:"time"`
	Remote     string    `json:"remote"`
	Client     string    `json:"client,omitempty"`
	Tool       string    `json:"tool"`
	Args       string    `json:"args,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
}

// Logger writes audit entries.
type Logger struct {
	mu        sync.Mutex
	dir       string
	day       string
	f         *os.File
	recent    []Entry
	retention int
}

const recentMax = 50

// New creates a logger writing into dir, pruning files older than retentionDays.
func New(dir string, retentionDays int) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	l := &Logger{dir: dir, retention: retentionDays}
	l.prune()
	return l, nil
}

// Dir returns the log directory.
func (l *Logger) Dir() string { return l.dir }

// Record appends an entry.
func (l *Logger) Record(e Entry) {
	if len(e.Args) > 2000 {
		e.Args = e.Args[:2000] + "…"
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	l.recent = append(l.recent, e)
	if len(l.recent) > recentMax {
		l.recent = l.recent[len(l.recent)-recentMax:]
	}

	day := e.Time.Format("2006-01-02")
	if day != l.day || l.f == nil {
		if l.f != nil {
			l.f.Close()
		}
		f, err := os.OpenFile(filepath.Join(l.dir, "audit-"+day+".jsonl"),
			os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			l.f = nil
			return
		}
		l.f, l.day = f, day
		go l.prune()
	}
	b, _ := json.Marshal(e)
	l.f.Write(append(b, '\n'))
}

// Recent returns up to n most recent entries, newest first.
func (l *Logger) Recent(n int) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Entry, 0, n)
	for i := len(l.recent) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, l.recent[i])
	}
	return out
}

// Close flushes and closes the current file.
func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

func (l *Logger) prune() {
	if l.retention <= 0 {
		return
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -l.retention).Format("2006-01-02")
	var names []string
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "audit-") && strings.HasSuffix(n, ".jsonl") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		day := strings.TrimSuffix(strings.TrimPrefix(n, "audit-"), ".jsonl")
		if day < cutoff {
			os.Remove(filepath.Join(l.dir, n))
		}
	}
}
