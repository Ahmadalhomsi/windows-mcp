//go:build windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"winmcp/internal/execx"
	"winmcp/internal/psrun"
)

func formatExec(res execx.Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "exit_code: %d | duration: %dms", res.ExitCode, res.DurationMS)
	if res.TimedOut {
		b.WriteString(" | TIMED OUT (process tree killed)")
	}
	if res.Truncated {
		b.WriteString(" | output truncated")
	}
	b.WriteString("\n--- stdout ---\n")
	b.WriteString(strings.TrimRight(res.Stdout, "\r\n"))
	if s := strings.TrimSpace(res.Stderr); s != "" {
		b.WriteString("\n--- stderr ---\n")
		b.WriteString(s)
	}
	return b.String()
}

func registerExec(s *mcp.Server, env *Env) {
	type psIn struct {
		Script         string `json:"script" jsonschema:"PowerShell script to run (Windows PowerShell 5.1, non-interactive)"`
		TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"default 120; the whole process tree is killed on timeout"`
	}
	add(s, env, CatExec, &mcp.Tool{
		Name: "run_powershell",
		Description: "Run a Windows PowerShell 5.1 script on the PC and return exit code, stdout and stderr. " +
			"Runs hidden and non-interactive: never use commands that prompt (add -Confirm:$false / -Force), open GUIs or wait for input. " +
			"Prefer the dedicated read-only tools when they fit. Pipe objects to ConvertTo-Json or Format-Table -AutoSize | Out-String -Width 300 for readable output. " +
			"Ask the technician before running anything that changes the system.",
	}, func(ctx context.Context, in psIn) (*mcp.CallToolResult, error) {
		if strings.TrimSpace(in.Script) == "" {
			return nil, errors.New("script is empty")
		}
		c := env.Config.Get()
		timeout := time.Duration(clamp(in.TimeoutSeconds, 120, 1, c.MaxExecTimeoutSec)) * time.Second
		res, err := psrun.Run(ctx, in.Script, nil, timeout, c.MaxOutputKB<<10)
		if err != nil {
			return nil, err
		}
		r := text(formatExec(res))
		r.IsError = res.ExitCode != 0 || res.TimedOut
		return r, nil
	})

	type cmdIn struct {
		Command        string `json:"command" jsonschema:"cmd.exe command line, e.g. 'ipconfig /all' or 'sfc /verifyonly'"`
		WorkingDir     string `json:"working_dir,omitempty" jsonschema:"working directory"`
		TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"default 120; the whole process tree is killed on timeout"`
	}
	add(s, env, CatExec, &mcp.Tool{
		Name:        "run_cmd",
		Description: "Run a cmd.exe command line (code page set to UTF-8) and return exit code, stdout and stderr. Same rules as run_powershell: non-interactive, no prompts.",
	}, func(ctx context.Context, in cmdIn) (*mcp.CallToolResult, error) {
		if strings.TrimSpace(in.Command) == "" {
			return nil, errors.New("command is empty")
		}
		c := env.Config.Get()
		timeout := time.Duration(clamp(in.TimeoutSeconds, 120, 1, c.MaxExecTimeoutSec)) * time.Second
		comspec := filepath.Join(os.Getenv("SystemRoot"), `System32\cmd.exe`)
		raw := fmt.Sprintf(`"%s" /d /s /c "chcp 65001 >nul & %s"`, comspec, in.Command)
		res, err := execx.Run(ctx, comspec, nil, execx.Options{
			Dir: expandOrEmpty(in.WorkingDir), Timeout: timeout, MaxOutput: c.MaxOutputKB << 10, RawCmdLine: raw,
		})
		if err != nil {
			return nil, err
		}
		r := text(formatExec(res))
		r.IsError = res.ExitCode != 0 || res.TimedOut
		return r, nil
	})
}

func expandOrEmpty(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	return expand(p)
}
