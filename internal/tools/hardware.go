//go:build windows

package tools

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerHardware(s *mcp.Server, env *Env) {
	type hwIn struct {
		IncludeUSB bool   `json:"include_usb,omitempty" jsonschema:"also list all present USB/HID devices (barcode scanners, card readers, scales…)"`
		Class      string `json:"class,omitempty" jsonschema:"also list all devices of this PnP class, e.g. Printer, Ports, Monitor, Display, Image, Keyboard, HIDClass, USB"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name: "hardware_devices",
		Description: "Device Manager view: devices with problems (error code + meaning), serial/COM ports with their mapping (receipt printers, " +
			"customer displays, cash drawers, scales), display adapters, and optionally USB/HID devices or a specific device class.",
	}, func(ctx context.Context, in hwIn) (*mcp.CallToolResult, error) {
		return jsonResult(deviceReport(in.IncludeUSB, in.Class))
	})

	add(s, env, CatRead, &mcp.Tool{
		Name: "printers",
		Description: "Printers and printing: Print Spooler service state, every printer with status/error (offline, paper out, jammed…), " +
			"driver and port, queued print jobs, and TCP/IP printer ports with their IP addresses.",
	}, func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
		return ps(ctx, scriptPrinters, nil, 90*time.Second)
	})
}

const scriptPrinters = `
$pst = @{ 1='Other'; 2='Unknown'; 3='Idle'; 4='Printing'; 5='Warming up'; 6='Stopped printing'; 7='Offline' }
$err = @{ 0='Unknown'; 1='Other'; 2='No error'; 3='Low paper'; 4='No paper'; 5='Low toner'; 6='No toner'; 7='Door open'; 8='Jammed'; 9='Offline'; 10='Service requested'; 11='Output bin full' }
$sp = Get-Service -Name Spooler -ErrorAction SilentlyContinue
$printers = @(Get-CimInstance Win32_Printer -ErrorAction SilentlyContinue | Sort-Object Name | ForEach-Object {
  [pscustomobject]@{
    name           = $_.Name
    default        = $_.Default
    status         = $pst[[int]$_.PrinterStatus]
    error_state    = $err[[int]$_.DetectedErrorState]
    work_offline   = $_.WorkOffline
    driver         = $_.DriverName
    port           = $_.PortName
    shared         = $_.Shared
    network        = $_.Network
  }
})
$jobs = @(Get-CimInstance Win32_PrintJob -ErrorAction SilentlyContinue | ForEach-Object {
  [pscustomobject]@{
    printer   = ($_.Name -split ',')[0]
    job_id    = $_.JobId
    document  = $_.Document
    owner     = $_.Owner
    status    = $_.JobStatus
    submitted = $(if ($_.TimeSubmitted) { $_.TimeSubmitted.ToString('yyyy-MM-dd HH:mm:ss') })
    pages     = $_.TotalPages
    size_kb   = [math]::Round($_.Size / 1KB, 1)
  }
})
$tcp = @(Get-CimInstance Win32_TCPIPPrinterPort -ErrorAction SilentlyContinue | ForEach-Object {
  [pscustomobject]@{ port = $_.Name; host = $_.HostAddress; port_number = $_.PortNumber; protocol = $(if ($_.Protocol -eq 1) { 'RAW' } else { 'LPR' }); snmp = $_.SNMPEnabled }
})
[pscustomobject]@{
  spooler     = [pscustomobject]@{ status = [string]$sp.Status; start_type = [string]$sp.StartType }
  printers    = $printers
  jobs        = $jobs
  tcpip_ports = $tcp
} | ConvertTo-Json -Depth 4 -Compress
`
