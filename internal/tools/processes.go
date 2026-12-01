//go:build windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"winmcp/internal/execx"
)

func registerProcesses(s *mcp.Server, env *Env) {
	type listIn struct {
		Name               string `json:"name,omitempty" jsonschema:"filter by process name (substring or wildcard, e.g. 'pos' or 'sql*')"`
		SortBy             string `json:"sort_by,omitempty" jsonschema:"memory (default), cpu, name or pid"`
		Limit              int    `json:"limit,omitempty" jsonschema:"max rows (default 40, max 500)"`
		IncludeCommandLine bool   `json:"include_command_line,omitempty" jsonschema:"also return each process's full command line (slower)"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name: "list_processes",
		Description: "List running processes with CPU %, CPU seconds, memory, handles, threads, session, start time, path, " +
			"and whether a GUI process is responding (responding=false means the window is hung).",
	}, func(ctx context.Context, in listIn) (*mcp.CallToolResult, error) {
		args := map[string]any{
			"name":                 likePattern(in.Name),
			"sort_by":              strings.ToLower(in.SortBy),
			"limit":                clamp(in.Limit, 40, 1, 500),
			"include_command_line": in.IncludeCommandLine,
		}
		return ps(ctx, scriptProcesses, args, 90*time.Second)
	})

	type killIn struct {
		PID  int    `json:"pid,omitempty" jsonschema:"process id to terminate"`
		Name string `json:"name,omitempty" jsonschema:"image name to terminate, e.g. 'pos.exe' (all instances)"`
		Tree bool   `json:"tree,omitempty" jsonschema:"also terminate child processes"`
	}
	add(s, env, CatModify, &mcp.Tool{
		Name:        "kill_process",
		Description: "Forcefully terminate a process by PID or image name (taskkill /F). Unsaved data in that program is lost - confirm with the technician first.",
	}, func(ctx context.Context, in killIn) (*mcp.CallToolResult, error) {
		if (in.PID == 0) == (in.Name == "") {
			return nil, errors.New("specify exactly one of pid or name")
		}
		if in.PID == os.Getpid() {
			return nil, errors.New("refusing to kill the agent itself")
		}
		args := []string{"/F"}
		if in.Tree {
			args = append(args, "/T")
		}
		if in.PID != 0 {
			args = append(args, "/PID", strconv.Itoa(in.PID))
		} else {
			if strings.ContainsAny(in.Name, "*?") {
				return nil, errors.New("wildcards are not allowed in name")
			}
			if !strings.HasSuffix(strings.ToLower(in.Name), ".exe") {
				in.Name += ".exe"
			}
			args = append(args, "/IM", in.Name)
		}
		res, err := execx.Run(ctx, filepath.Join(os.Getenv("SystemRoot"), `System32\taskkill.exe`), args,
			execx.Options{Timeout: 30 * time.Second})
		if err != nil {
			return nil, err
		}
		out := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("taskkill exit %d: %s", res.ExitCode, out)
		}
		return text(out), nil
	})
}

const scriptProcesses = `
$lp = [int](Get-CimInstance Win32_ComputerSystem).NumberOfLogicalProcessors
if ($lp -lt 1) { $lp = 1 }
$perf = @{}
Get-CimInstance Win32_PerfFormattedData_PerfProc_Process -ErrorAction SilentlyContinue | ForEach-Object { $perf[[int]$_.IDProcess] = $_.PercentProcessorTime }
$cmd = @{}
if ($A.include_command_line) { Get-CimInstance Win32_Process | ForEach-Object { $cmd[[int]$_.ProcessId] = $_.CommandLine } }
$procs = @(Get-Process | Where-Object { -not $A.name -or $_.ProcessName -like $A.name -or "$($_.ProcessName).exe" -like $A.name })
$rows = foreach ($p in $procs) {
  $start = $null; try { $start = $p.StartTime.ToString('yyyy-MM-dd HH:mm:ss') } catch {}
  $path = $null;  try { $path = $p.Path } catch {}
  $cpu = $null
  if ($perf.ContainsKey([int]$p.Id) -and $p.Id -ne 0) { $cpu = [math]::Round($perf[[int]$p.Id] / $lp, 1) }
  $o = [ordered]@{
    pid         = $p.Id
    name        = $p.ProcessName
    cpu_pct     = $cpu
    cpu_seconds = [math]::Round($p.CPU, 1)
    mem_mb      = [math]::Round($p.WorkingSet64 / 1MB, 1)
    private_mb  = [math]::Round($p.PrivateMemorySize64 / 1MB, 1)
    handles     = $p.HandleCount
    threads     = $p.Threads.Count
    session     = $p.SessionId
    responding  = $p.Responding
    start       = $start
    path        = $path
  }
  if ($p.MainWindowTitle) { $o.window_title = $p.MainWindowTitle }
  if ($A.include_command_line) { $o.command_line = $cmd[[int]$p.Id] }
  [pscustomobject]$o
}
$sort = switch ($A.sort_by) { 'cpu' { 'cpu_pct' } 'name' { 'name' } 'pid' { 'pid' } default { 'mem_mb' } }
$desc = $sort -in @('cpu_pct', 'mem_mb')
$rows = @($rows | Sort-Object $sort -Descending:$desc | Select-Object -First $A.limit)
[pscustomobject]@{ total = $procs.Count; shown = $rows.Count; processes = $rows } | ConvertTo-Json -Depth 3 -Compress
`
