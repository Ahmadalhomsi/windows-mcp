//go:build windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"winmcp/internal/execx"
)

type fileEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Dir      bool   `json:"dir,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Modified string `json:"modified"`
	Hidden   bool   `json:"hidden,omitempty"`
}

func expand(p string) string {
	p = os.ExpandEnv(p) // supports $VAR / ${VAR}
	// Also expand %VAR% Windows style.
	for {
		i := strings.Index(p, "%")
		if i < 0 {
			break
		}
		j := strings.Index(p[i+1:], "%")
		if j < 0 {
			break
		}
		name := p[i+1 : i+1+j]
		val, ok := os.LookupEnv(name)
		if !ok {
			break
		}
		p = p[:i] + val + p[i+2+j:]
	}
	return filepath.Clean(p)
}

func registerFiles(s *mcp.Server, env *Env) {
	type listIn struct {
		Path    string `json:"path" jsonschema:"directory path; environment variables like %ProgramData% are expanded"`
		Pattern string `json:"pattern,omitempty" jsonschema:"optional glob on file name, e.g. *.log"`
		SortBy  string `json:"sort_by,omitempty" jsonschema:"name (default), modified (newest first) or size (largest first)"`
		Limit   int    `json:"limit,omitempty" jsonschema:"max entries (default 300, max 2000)"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "list_directory",
		Description: "List a directory's files and subfolders with size and modification time.",
	}, func(ctx context.Context, in listIn) (*mcp.CallToolResult, error) {
		dir := expand(in.Path)
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		var out []fileEntry
		for _, e := range ents {
			if in.Pattern != "" {
				if ok, _ := filepath.Match(strings.ToLower(in.Pattern), strings.ToLower(e.Name())); !ok {
					continue
				}
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, toEntry(info, ""))
		}
		sortEntries(out, in.SortBy)
		total := len(out)
		limit := clamp(in.Limit, 300, 1, 2000)
		if len(out) > limit {
			out = out[:limit]
		}
		return jsonResult(map[string]any{"path": dir, "total": total, "shown": len(out), "entries": out})
	})

	type readIn struct {
		Path      string `json:"path" jsonschema:"file path"`
		TailLines int    `json:"tail_lines,omitempty" jsonschema:"return only the last N lines (ideal for log files)"`
		Offset    int64  `json:"offset,omitempty" jsonschema:"byte offset to start reading from (ignored with tail_lines)"`
		MaxBytes  int    `json:"max_bytes,omitempty" jsonschema:"max bytes to read (default 200000)"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name: "read_file",
		Description: "Read a text file (also works while another program has it open, e.g. live log files). " +
			"Detects UTF-8/UTF-16 and falls back to the Windows ANSI code page. Use tail_lines for big logs.",
	}, func(ctx context.Context, in readIn) (*mcp.CallToolResult, error) {
		maxOut := env.Config.Get().MaxOutputKB << 10
		maxBytes := clamp(in.MaxBytes, 200_000, 1, maxOut)
		p := expand(in.Path)
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if st.IsDir() {
			return nil, errors.New("path is a directory; use list_directory")
		}
		size := st.Size()
		start := in.Offset
		if in.TailLines > 0 {
			// Read enough of the end of the file to contain N lines.
			start = max(0, size-int64(maxBytes))
		}
		if start > size {
			start = size
		}
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, err
		}
		buf, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
		if err != nil {
			return nil, err
		}
		if isBinary(buf) {
			return nil, fmt.Errorf("file looks binary (%d bytes); not returning it as text", size)
		}
		content := execx.DecodeText(buf)
		if in.TailLines > 0 {
			lines := strings.Split(strings.TrimRight(content, "\r\n"), "\n")
			if start > 0 && len(lines) > 0 {
				lines = lines[1:] // first line is probably partial
			}
			if len(lines) > in.TailLines {
				lines = lines[len(lines)-in.TailLines:]
			}
			content = strings.Join(lines, "\n")
		}
		end := start + int64(len(buf))
		header := fmt.Sprintf("# %s | size %d bytes | modified %s | bytes %d-%d",
			p, size, st.ModTime().Format("2006-01-02 15:04:05"), start, end)
		if end < size && in.TailLines == 0 {
			header += fmt.Sprintf(" | MORE: continue with offset=%d", end)
		}
		return text(header + "\n" + content), nil
	})

	type writeIn struct {
		Path       string `json:"path" jsonschema:"file path"`
		Content    string `json:"content" jsonschema:"text to write"`
		Append     bool   `json:"append,omitempty" jsonschema:"append instead of overwrite"`
		Encoding   string `json:"encoding,omitempty" jsonschema:"utf8 (default) or utf8bom"`
		NoBackup   bool   `json:"no_backup,omitempty" jsonschema:"skip creating a .bak copy of an existing file before overwriting"`
		CreateDirs bool   `json:"create_dirs,omitempty" jsonschema:"create missing parent folders"`
	}
	add(s, env, CatModify, &mcp.Tool{
		Name:        "write_file",
		Description: "Write or append a text file. By default an existing file is first copied to <name>.<timestamp>.bak so changes can be rolled back.",
	}, func(ctx context.Context, in writeIn) (*mcp.CallToolResult, error) {
		p := expand(in.Path)
		if in.CreateDirs {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return nil, err
			}
		}
		backup := ""
		if _, err := os.Stat(p); err == nil && !in.NoBackup && !in.Append {
			backup = fmt.Sprintf("%s.%s.bak", p, time.Now().Format("20060102-150405"))
			if err := copyFile(p, backup); err != nil {
				return nil, fmt.Errorf("backup failed: %w", err)
			}
		}
		flags := os.O_CREATE | os.O_WRONLY
		if in.Append {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_TRUNC
		}
		f, err := os.OpenFile(p, flags, 0o644)
		if err != nil {
			return nil, err
		}
		data := []byte(in.Content)
		if in.Encoding == "utf8bom" && !in.Append {
			data = append([]byte{0xEF, 0xBB, 0xBF}, data...)
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
		return jsonResult(map[string]any{"ok": true, "path": p, "bytes": len(data), "backup": backup})
	})

	type findIn struct {
		Root          string  `json:"root" jsonschema:"folder to search"`
		Pattern       string  `json:"pattern" jsonschema:"glob on file name, e.g. *.log or *pos*.exe"`
		MaxDepth      int     `json:"max_depth,omitempty" jsonschema:"max folder depth (default 6)"`
		MaxResults    int     `json:"max_results,omitempty" jsonschema:"default 200, max 2000"`
		ModifiedHours float64 `json:"modified_within_hours,omitempty" jsonschema:"only files modified within this many hours"`
		MinSizeMB     float64 `json:"min_size_mb,omitempty" jsonschema:"only files at least this big"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "find_files",
		Description: "Recursively search for files by name pattern, optionally filtered by recent modification or size. Results sorted newest first.",
	}, func(ctx context.Context, in findIn) (*mcp.CallToolResult, error) {
		root := expand(in.Root)
		pat := strings.ToLower(in.Pattern)
		if pat == "" {
			pat = "*"
		}
		depth := clamp(in.MaxDepth, 6, 1, 30)
		limit := clamp(in.MaxResults, 200, 1, 2000)
		var cutoff time.Time
		if in.ModifiedHours > 0 {
			cutoff = time.Now().Add(-time.Duration(in.ModifiedHours * float64(time.Hour)))
		}
		minSize := int64(in.MinSizeMB * 1024 * 1024)
		rootDepth := strings.Count(root, string(os.PathSeparator))
		deadline := time.Now().Add(90 * time.Second)

		var out []fileEntry
		scanned, stopped := 0, ""
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				stopped = "time limit reached"
				return fs.SkipAll
			}
			if d.IsDir() {
				if strings.Count(path, string(os.PathSeparator))-rootDepth >= depth {
					return fs.SkipDir
				}
				return nil
			}
			scanned++
			if ok, _ := filepath.Match(pat, strings.ToLower(d.Name())); !ok {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if (!cutoff.IsZero() && info.ModTime().Before(cutoff)) || info.Size() < minSize {
				return nil
			}
			out = append(out, toEntry(info, path))
			if len(out) >= limit*5 {
				stopped = "too many matches; refine the pattern"
				return fs.SkipAll
			}
			return nil
		})
		sortEntries(out, "modified")
		total := len(out)
		if len(out) > limit {
			out = out[:limit]
		}
		return jsonResult(map[string]any{"root": root, "files_scanned": scanned, "matches": total,
			"shown": len(out), "stopped_early": stopped, "files": out})
	})
}

func toEntry(info fs.FileInfo, path string) fileEntry {
	e := fileEntry{
		Name:     info.Name(),
		Path:     path,
		Dir:      info.IsDir(),
		Modified: info.ModTime().Format("2006-01-02 15:04:05"),
	}
	if !e.Dir {
		e.Size = info.Size()
	}
	if attrs, ok := info.Sys().(*syscallWin32FileAttributeData); ok {
		e.Hidden = attrs.FileAttributes&0x2 != 0
	}
	return e
}

func sortEntries(es []fileEntry, by string) {
	switch by {
	case "modified":
		sort.Slice(es, func(i, j int) bool { return es[i].Modified > es[j].Modified })
	case "size":
		sort.Slice(es, func(i, j int) bool { return es[i].Size > es[j].Size })
	default:
		sort.Slice(es, func(i, j int) bool {
			if es[i].Dir != es[j].Dir {
				return es[i].Dir
			}
			return strings.ToLower(es[i].Name) < strings.ToLower(es[j].Name)
		})
	}
}

func isBinary(b []byte) bool {
	if len(b) >= 2 && (b[0] == 0xFF && b[1] == 0xFE || b[0] == 0xFE && b[1] == 0xFF) {
		return false // UTF-16 text
	}
	n := min(len(b), 8000)
	for _, c := range b[:n] {
		if c == 0 {
			return true
		}
	}
	return false
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

type syscallWin32FileAttributeData = syscall.Win32FileAttributeData
