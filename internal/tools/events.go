//go:build windows

package tools

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerEvents(s *mcp.Server, env *Env) {
	type evIn struct {
		LogName    string `json:"log_name,omitempty" jsonschema:"event log name, e.g. System (default), Application, Setup, 'Microsoft-Windows-PrintService/Admin'"`
		Levels     []int  `json:"levels,omitempty" jsonschema:"severity levels: 1 Critical, 2 Error, 3 Warning, 4 Information (default [1,2,3])"`
		Hours      int    `json:"hours,omitempty" jsonschema:"look back this many hours (default 24, max 2160)"`
		MaxEvents  int    `json:"max_events,omitempty" jsonschema:"max events returned (default 50, max 500)"`
		Provider   string `json:"provider,omitempty" jsonschema:"filter by provider/source name"`
		EventIDs   []int  `json:"event_ids,omitempty" jsonschema:"filter by event IDs"`
		Contains   string `json:"contains,omitempty" jsonschema:"case-insensitive text the message must contain"`
		MaxMessage int    `json:"max_message_chars,omitempty" jsonschema:"truncate each message (default 800)"`
		ListLogs   bool   `json:"list_logs,omitempty" jsonschema:"instead of events, list all non-empty event logs on this PC (useful to find application-specific logs)"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "get_event_logs",
		Description: "Query the Windows event logs (newest first) with filters for log, level, time window, provider, event id and message text. Use list_logs=true to discover available logs.",
	}, func(ctx context.Context, in evIn) (*mcp.CallToolResult, error) {
		if in.LogName == "" {
			in.LogName = "System"
		}
		if len(in.Levels) == 0 {
			in.Levels = []int{1, 2, 3}
		}
		maxEv := clamp(in.MaxEvents, 50, 1, 500)
		scan := maxEv
		if in.Contains != "" {
			scan = 5000
		}
		return ps(ctx, scriptEvents, map[string]any{
			"log_name": in.LogName, "levels": in.Levels, "hours": clamp(in.Hours, 24, 1, 2160),
			"max_events": maxEv, "scan_max": scan, "provider": in.Provider, "event_ids": in.EventIDs,
			"contains": in.Contains, "max_message": clamp(in.MaxMessage, 800, 100, 10000), "list_logs": in.ListLogs,
		}, 2*time.Minute)
	})

	type crashIn struct {
		Days int `json:"days,omitempty" jsonschema:"look back this many days (default 7, max 90)"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name: "crash_summary",
		Description: "One-shot stability report: application crashes and hangs grouped by program, .NET runtime crashes, " +
			"blue screens (BugCheck), unexpected shutdowns/power loss, WHEA hardware errors, disk/storage errors and minidump files. " +
			"Start here for 'the program keeps closing / freezing / the PC restarts by itself' problems.",
	}, func(ctx context.Context, in crashIn) (*mcp.CallToolResult, error) {
		return ps(ctx, scriptCrash, map[string]any{"days": clamp(in.Days, 7, 1, 90)}, 3*time.Minute)
	})
}

const scriptEvents = `
if ($A.list_logs) {
  $logs = @(Get-WinEvent -ListLog * -ErrorAction SilentlyContinue | Where-Object { $_.RecordCount -gt 0 } | Sort-Object LastWriteTime -Descending | ForEach-Object {
    [pscustomobject]@{ log = $_.LogName; records = $_.RecordCount; last_write = $(if ($_.LastWriteTime) { $_.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss') }) }
  })
  ConvertTo-Json -InputObject $logs -Depth 3 -Compress
  return
}
$fh = @{ LogName = $A.log_name; StartTime = (Get-Date).AddHours(-[double]$A.hours) }
if ($A.levels -and @($A.levels).Count -gt 0) { $fh.Level = [int[]]@($A.levels) }
if ($A.provider) { $fh.ProviderName = $A.provider }
if ($A.event_ids -and @($A.event_ids).Count -gt 0) { $fh.Id = [int[]]@($A.event_ids) }
$ev = @()
try {
  $ev = @(Get-WinEvent -FilterHashtable $fh -MaxEvents $A.scan_max -ErrorAction Stop)
} catch {
  if ($_.FullyQualifiedErrorId -notlike 'NoMatchingEventsFound*') { throw }
}
if ($A.contains) {
  $needle = [string]$A.contains
  $ev = @($ev | Where-Object { $_.Message -and $_.Message.IndexOf($needle, [StringComparison]::OrdinalIgnoreCase) -ge 0 })
}
$rows = @($ev | Select-Object -First $A.max_events | ForEach-Object {
  $m = $_.Message
  if (-not $m) { $m = (@($_.Properties | ForEach-Object { $_.Value }) -join ' | ') }
  if ($m.Length -gt $A.max_message) { $m = $m.Substring(0, $A.max_message) + '...' }
  [pscustomobject]@{
    time     = $_.TimeCreated.ToString('yyyy-MM-dd HH:mm:ss')
    level    = $_.LevelDisplayName
    id       = $_.Id
    provider = $_.ProviderName
    message  = $m
  }
})
[pscustomobject]@{ log = $A.log_name; returned = $rows.Count; events = $rows } | ConvertTo-Json -Depth 3 -Compress
`

const scriptCrash = `
$since = (Get-Date).AddDays(-[double]$A.days)
function Q($log, $ids, $prov) {
  $h = @{ LogName = $log; StartTime = $since }
  if ($ids)  { $h.Id = [int[]]$ids }
  if ($prov) { $h.ProviderName = $prov }
  try { @(Get-WinEvent -FilterHashtable $h -MaxEvents 3000 -ErrorAction Stop) } catch { @() }
}
function Short($m, $n) {
  if (-not $m) { return $null }
  $m = ($m -replace '\s+', ' ').Trim()
  if ($m.Length -gt $n) { $m.Substring(0, $n) + '...' } else { $m }
}
function T($e) { $e.TimeCreated.ToString('yyyy-MM-dd HH:mm:ss') }
function GroupBy($events, [scriptblock]$key) {
  @($events | Group-Object $key | Sort-Object Count -Descending | Select-Object -First 15 | ForEach-Object {
    $last = $_.Group | Sort-Object TimeCreated -Descending | Select-Object -First 1
    [pscustomobject]@{ program = $_.Name; count = $_.Count; last = (T $last); sample = (Short $last.Message 700) }
  })
}
function Recent($events, $n, $len) {
  @($events | Sort-Object TimeCreated -Descending | Select-Object -First $n | ForEach-Object {
    [pscustomobject]@{ time = (T $_); id = $_.Id; provider = $_.ProviderName; message = (Short $_.Message $len) }
  })
}

$appCrash = Q 'Application' @(1000) 'Application Error'
$appHang  = Q 'Application' @(1002) 'Application Hang'
$dotnet   = Q 'Application' @(1026) '.NET Runtime'
$bsod     = Q 'System' @(1001) 'Microsoft-Windows-WER-SystemErrorReporting'
$power    = @(Q 'System' @(41) 'Microsoft-Windows-Kernel-Power') + @(Q 'System' @(6008) 'EventLog')
$whea     = Q 'System' $null 'Microsoft-Windows-WHEA-Logger'
$disk     = @(Q 'System' @(7, 11, 15, 51, 52, 55, 98, 129, 153, 157) $null | Where-Object { $_.ProviderName -match 'disk|ntfs|stor|iaStor|nvme|volmgr|partmgr' })

$dumps = @()
foreach ($d in @("$env:SystemRoot\Minidump", "$env:SystemRoot")) {
  try {
    $dumps += @(Get-ChildItem -Path $d -Filter '*.dmp' -File -ErrorAction Stop | Where-Object { $_.LastWriteTime -ge $since } | ForEach-Object {
      [pscustomobject]@{ file = $_.FullName; time = $_.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss'); size_mb = [math]::Round($_.Length / 1MB, 1) }
    })
  } catch {}
}

[pscustomobject]@{
  period_days          = $A.days
  application_crashes  = @(GroupBy $appCrash { $_.Properties[0].Value })
  application_hangs    = @(GroupBy $appHang  { $_.Properties[0].Value })
  dotnet_crashes       = @(GroupBy $dotnet   { if ($_.Message -match 'Application:\s*(\S+)') { $matches[1] } else { 'unknown' } })
  blue_screens         = @(Recent $bsod 10 500)
  unexpected_shutdowns = @(Recent $power 15 300)
  whea_hardware_errors = [pscustomobject]@{ count = $whea.Count; recent = @(Recent $whea 5 400) }
  disk_errors          = [pscustomobject]@{ count = $disk.Count; recent = @(Recent $disk 10 300) }
  crash_dumps          = $dumps
} | ConvertTo-Json -Depth 5 -Compress
`
