//go:build windows

package tools

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerServices(s *mcp.Server, env *Env) {
	type listIn struct {
		Name         string `json:"name,omitempty" jsonschema:"filter by service name or display name (substring or wildcard)"`
		State        string `json:"state,omitempty" jsonschema:"Running, Stopped, Paused, Start Pending or Stop Pending"`
		ProblemsOnly bool   `json:"problems_only,omitempty" jsonschema:"only services set to Automatic that are not running (some trigger-start services are normally stopped)"`
		Limit        int    `json:"limit,omitempty" jsonschema:"max rows (default 300)"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "list_services",
		Description: "List Windows services with state, start mode, account, PID, exit code and binary path.",
	}, func(ctx context.Context, in listIn) (*mcp.CallToolResult, error) {
		return ps(ctx, scriptListServices, map[string]any{
			"name": likePattern(in.Name), "state": in.State, "problems_only": in.ProblemsOnly,
			"limit": clamp(in.Limit, 300, 1, 1000),
		}, 60*time.Second)
	})

	type ctlIn struct {
		Name        string `json:"name" jsonschema:"exact service name (not display name), e.g. 'Spooler'"`
		Action      string `json:"action" jsonschema:"start, stop, restart or set_startup"`
		StartupType string `json:"startup_type,omitempty" jsonschema:"for set_startup: automatic, automatic_delayed, manual or disabled"`
	}
	add(s, env, CatModify, &mcp.Tool{
		Name:        "control_service",
		Description: "Start, stop or restart a Windows service, or change its startup type. Usually requires the agent to run as administrator.",
	}, func(ctx context.Context, in ctlIn) (*mcp.CallToolResult, error) {
		if in.Name == "" || strings.ContainsAny(in.Name, "*?[]") {
			return nil, errors.New("name must be an exact service name without wildcards")
		}
		switch in.Action {
		case "start", "stop", "restart":
		case "set_startup":
			switch in.StartupType {
			case "automatic", "automatic_delayed", "manual", "disabled":
			default:
				return nil, errors.New("startup_type must be automatic, automatic_delayed, manual or disabled")
			}
		default:
			return nil, errors.New("action must be start, stop, restart or set_startup")
		}
		return ps(ctx, scriptControlService, in, 2*time.Minute)
	})
}

const scriptListServices = `
$svcs = @(Get-CimInstance Win32_Service)
if ($A.name)  { $svcs = @($svcs | Where-Object { $_.Name -like $A.name -or $_.DisplayName -like $A.name }) }
if ($A.state) { $svcs = @($svcs | Where-Object { $_.State -eq $A.state }) }
if ($A.problems_only) { $svcs = @($svcs | Where-Object { $_.StartMode -eq 'Auto' -and $_.State -ne 'Running' }) }
$rows = @($svcs | Sort-Object Name | Select-Object -First $A.limit | ForEach-Object {
  [pscustomobject]@{
    name         = $_.Name
    display_name = $_.DisplayName
    state        = $_.State
    start_mode   = $_.StartMode
    delayed_auto = $_.DelayedAutoStart
    account      = $_.StartName
    pid          = $_.ProcessId
    exit_code    = $_.ExitCode
    path         = $_.PathName
  }
})
[pscustomobject]@{ total = $svcs.Count; shown = $rows.Count; services = $rows } | ConvertTo-Json -Depth 3 -Compress
`

const scriptControlService = `
$name = $A.name
try {
  $null = Get-Service -Name $name -ErrorAction Stop
  switch ($A.action) {
    'start'   { Start-Service -Name $name -ErrorAction Stop }
    'stop'    { Stop-Service -Name $name -Force -ErrorAction Stop }
    'restart' { Restart-Service -Name $name -Force -ErrorAction Stop }
    'set_startup' {
      switch ($A.startup_type) {
        'automatic_delayed' {
          $o = & sc.exe config $name start= delayed-auto 2>&1
          if ($LASTEXITCODE -ne 0) { throw ($o -join ' ') }
        }
        default { Set-Service -Name $name -StartupType $A.startup_type -ErrorAction Stop }
      }
    }
  }
  $s = Get-Service -Name $name
  [pscustomobject]@{ ok = $true; name = $s.Name; status = [string]$s.Status; start_type = [string]$s.StartType } | ConvertTo-Json -Compress
} catch {
  $msg = $_.Exception.Message
  if ($_.Exception.InnerException) { $msg += ' | ' + $_.Exception.InnerException.Message }
  [pscustomobject]@{ ok = $false; error = $msg; hint = 'Service control usually requires the agent to run as administrator.' } | ConvertTo-Json -Compress
}
`
