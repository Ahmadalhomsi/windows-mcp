//go:build windows

// Package psrun executes Windows PowerShell 5.1 scripts safely.
//
// Arguments are never interpolated into script text: they are serialized to
// JSON and handed over through the WINMCP_ARGS environment variable, where the
// script reads them as $A.
package psrun

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"winmcp/internal/execx"
)

const preamble = `$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'
$WarningPreference = 'SilentlyContinue'
try { [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false } catch {}
$OutputEncoding = New-Object System.Text.UTF8Encoding $false
$A = $null
if ($env:WINMCP_ARGS) { $A = $env:WINMCP_ARGS | ConvertFrom-Json }
`

// Exe is the PowerShell binary used.
var Exe = filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)

// Run executes script with args available as $A.
func Run(ctx context.Context, script string, args any, timeout time.Duration, maxOutput int) (execx.Result, error) {
	dir := filepath.Join(os.TempDir(), "winmcp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return execx.Result{}, err
	}
	f, err := os.CreateTemp(dir, "s-*.ps1")
	if err != nil {
		return execx.Result{}, err
	}
	path := f.Name()
	defer os.Remove(path)

	// UTF-8 BOM so PowerShell 5.1 reads non-ASCII (e.g. Turkish) text correctly.
	_, err = f.Write(append([]byte{0xEF, 0xBB, 0xBF}, []byte(preamble+script)...))
	f.Close()
	if err != nil {
		return execx.Result{}, err
	}

	var env []string
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return execx.Result{}, fmt.Errorf("marshal args: %w", err)
		}
		env = append(env, "WINMCP_ARGS="+string(b))
	}
	return execx.Run(ctx, Exe,
		[]string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path},
		execx.Options{Env: env, Timeout: timeout, MaxOutput: maxOutput})
}

// JSON runs a script that prints a single JSON document and returns it.
// A non-empty stderr with empty stdout is reported as an error.
func JSON(ctx context.Context, script string, args any, timeout time.Duration) (string, error) {
	res, err := Run(ctx, script, args, timeout, 4<<20)
	if err != nil {
		return "", err
	}
	if res.TimedOut {
		return "", fmt.Errorf("powershell timed out after %s", timeout)
	}
	out := trimSpace(res.Stdout)
	if out == "" {
		if res.Stderr != "" {
			return "", fmt.Errorf("powershell error: %s", trimSpace(res.Stderr))
		}
		return "null", nil
	}
	return out, nil
}

var trimSpace = strings.TrimSpace
