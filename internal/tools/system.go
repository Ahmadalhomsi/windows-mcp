//go:build windows

package tools

import (
	"context"
	"os"
	"os/user"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/windows/registry"

	"winmcp/internal/buildinfo"
)

func registerSystem(s *mcp.Server, env *Env) {
	add(s, env, CatRead, &mcp.Tool{
		Name:        "agent_info",
		Description: "Information about the WinMCP agent itself: version, host, site name, whether it runs elevated (admin), which tool categories are allowed, and where its logs are. Call this first to learn what you can do on this PC.",
	}, func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
		c := env.Config.Get()
		host, _ := os.Hostname()
		u, _ := user.Current()
		username := ""
		if u != nil {
			username = u.Username
		}
		exe, _ := os.Executable()
		return jsonResult(map[string]any{
			"agent":          buildinfo.ProductName,
			"version":        buildinfo.Version,
			"commit":         buildinfo.Commit,
			"build_date":     buildinfo.Date,
			"hostname":       host,
			"site_name":      c.SiteName,
			"running_as":     username,
			"elevated":       env.Elevated,
			"listen_address": env.ListenAddr(),
			"uptime":         time.Since(env.Started).Round(time.Second).String(),
			"executable":     exe,
			"data_dir":       env.Config.Dir(),
			"permissions": map[string]bool{
				"read":       true,
				"exec":       !c.ReadOnly && c.AllowExec,
				"modify":     !c.ReadOnly && c.AllowModify,
				"screenshot": !c.ReadOnly && c.AllowScreenshot,
			},
			"read_only_mode":           c.ReadOnly,
			"max_exec_timeout_seconds": c.MaxExecTimeoutSec,
		})
	})

	add(s, env, CatRead, &mcp.Tool{
		Name:        "system_info",
		Description: "Overview of the PC: hardware model, serial, BIOS, Windows edition/build, uptime, pending reboot, CPU load, RAM/commit usage, disks with free space, time zone, locale, .NET Framework version and installed antivirus.",
	}, func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
		return ps(ctx, scriptSystemInfo, nil, 60*time.Second)
	})

	add(s, env, CatRead, &mcp.Tool{
		Name:        "storage_info",
		Description: "Physical disk health (media type, bus, health status, temperature, wear, power-on hours, read/write errors - reliability counters need admin), volumes and SMART failure prediction.",
	}, func(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
		return ps(ctx, scriptStorage, nil, 90*time.Second)
	})

	type swIn struct {
		Filter string `json:"filter,omitempty" jsonschema:"case-insensitive substring to match against name or publisher"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "installed_software",
		Description: "List installed programs (machine-wide 64/32-bit and current user) with version, publisher, install date and location.",
	}, func(ctx context.Context, in swIn) (*mcp.CallToolResult, error) {
		return jsonResult(installedSoftware(strings.ToLower(in.Filter)))
	})
}

type software struct {
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Publisher string `json:"publisher,omitempty"`
	Installed string `json:"install_date,omitempty"`
	Location  string `json:"location,omitempty"`
	Scope     string `json:"scope"`
}

func installedSoftware(filter string) []software {
	type src struct {
		root  registry.Key
		path  string
		scope string
	}
	srcs := []src{
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, "machine-64"},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`, "machine-32"},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, "user"},
	}
	seen := map[string]bool{}
	var out []software
	for _, sr := range srcs {
		k, err := registry.OpenKey(sr.root, sr.path, registry.READ)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, n := range names {
			sk, err := registry.OpenKey(sr.root, sr.path+`\`+n, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			get := func(v string) string { s, _, _ := sk.GetStringValue(v); return s }
			sw := software{
				Name: get("DisplayName"), Version: get("DisplayVersion"), Publisher: get("Publisher"),
				Installed: get("InstallDate"), Location: get("InstallLocation"), Scope: sr.scope,
			}
			sysComp, _, _ := sk.GetIntegerValue("SystemComponent")
			sk.Close()
			if sw.Name == "" || sysComp == 1 {
				continue
			}
			if filter != "" && !strings.Contains(strings.ToLower(sw.Name+" "+sw.Publisher), filter) {
				continue
			}
			key := sw.Name + "|" + sw.Version
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, sw)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

const scriptSystemInfo = `
function D($d) { if ($d) { $d.ToString('yyyy-MM-dd HH:mm:ss') } else { $null } }
$os   = Get-CimInstance Win32_OperatingSystem
$cs   = Get-CimInstance Win32_ComputerSystem
$bios = Get-CimInstance Win32_BIOS
$cpus = @(Get-CimInstance Win32_Processor)
$cv   = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
$net  = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\NET Framework Setup\NDP\v4\Full' -ErrorAction SilentlyContinue
$disks = @(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3' | ForEach-Object {
  $pct = $null
  if ($_.Size) { $pct = [math]::Round(100 * $_.FreeSpace / $_.Size, 1) }
  [pscustomobject]@{
    drive    = $_.DeviceID
    label    = $_.VolumeName
    fs       = $_.FileSystem
    size_gb  = [math]::Round($_.Size / 1GB, 1)
    free_gb  = [math]::Round($_.FreeSpace / 1GB, 1)
    free_pct = $pct
  }
})
$av = @(Get-CimInstance -Namespace root/SecurityCenter2 -ClassName AntiVirusProduct -ErrorAction SilentlyContinue | ForEach-Object { $_.displayName })
$reboot = (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending') -or
          (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired') -or
          [bool](Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager' -Name PendingFileRenameOperations -ErrorAction SilentlyContinue)
[pscustomobject]@{
  hostname           = $env:COMPUTERNAME
  domain             = $cs.Domain
  part_of_domain     = $cs.PartOfDomain
  logged_on_user     = $cs.UserName
  manufacturer       = $cs.Manufacturer
  model              = $cs.Model
  serial             = $bios.SerialNumber
  bios               = ("$($bios.Manufacturer) $($bios.SMBIOSBIOSVersion)").Trim()
  bios_date          = D $bios.ReleaseDate
  os                 = $os.Caption
  os_version         = $os.Version
  display_version    = $cv.DisplayVersion
  build              = "$($cv.CurrentBuild).$($cv.UBR)"
  edition            = $cv.EditionID
  arch               = $os.OSArchitecture
  install_date       = D $os.InstallDate
  last_boot          = D $os.LastBootUpTime
  uptime_hours       = [math]::Round(((Get-Date) - $os.LastBootUpTime).TotalHours, 1)
  pending_reboot     = $reboot
  cpu                = ($cpus[0].Name).Trim()
  cpu_sockets        = $cpus.Count
  cpu_cores          = ($cpus | Measure-Object NumberOfCores -Sum).Sum
  logical_processors = $cs.NumberOfLogicalProcessors
  cpu_load_pct       = ($cpus | Measure-Object LoadPercentage -Average).Average
  ram_total_gb       = [math]::Round($cs.TotalPhysicalMemory / 1GB, 1)
  ram_free_gb        = [math]::Round($os.FreePhysicalMemory / 1MB, 1)
  ram_used_pct       = [math]::Round(100 * (1 - ($os.FreePhysicalMemory * 1KB) / $cs.TotalPhysicalMemory), 1)
  commit_used_gb     = [math]::Round(($os.TotalVirtualMemorySize - $os.FreeVirtualMemory) / 1MB, 1)
  commit_limit_gb    = [math]::Round($os.TotalVirtualMemorySize / 1MB, 1)
  process_count      = $os.NumberOfProcesses
  timezone           = (Get-TimeZone).Id
  local_time         = (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')
  culture            = (Get-Culture).Name
  ui_language        = (Get-UICulture).Name
  dotnet_framework   = $net.Version
  antivirus          = $av
  disks              = $disks
} | ConvertTo-Json -Depth 4 -Compress
`

const scriptStorage = `
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$phys = @(Get-PhysicalDisk -ErrorAction SilentlyContinue | ForEach-Object {
  $rc = $null
  try { $rc = $_ | Get-StorageReliabilityCounter -ErrorAction Stop } catch {}
  [pscustomobject]@{
    name           = $_.FriendlyName
    media          = [string]$_.MediaType
    bus            = [string]$_.BusType
    health         = [string]$_.HealthStatus
    status         = ($_.OperationalStatus -join ',')
    size_gb        = [math]::Round($_.Size / 1GB, 1)
    temperature_c  = $rc.Temperature
    wear_pct       = $rc.Wear
    power_on_hours = $rc.PowerOnHours
    read_errors    = $rc.ReadErrorsTotal
    write_errors   = $rc.WriteErrorsTotal
  }
})
$vols = @(Get-Volume -ErrorAction SilentlyContinue | Where-Object { $_.DriveLetter } | Sort-Object DriveLetter | ForEach-Object {
  [pscustomobject]@{
    letter  = [string]$_.DriveLetter
    label   = $_.FileSystemLabel
    type    = [string]$_.DriveType
    fs      = $_.FileSystem
    health  = [string]$_.HealthStatus
    size_gb = [math]::Round($_.Size / 1GB, 1)
    free_gb = [math]::Round($_.SizeRemaining / 1GB, 1)
  }
})
$smart = @(Get-CimInstance -Namespace root/wmi -ClassName MSStorageDriver_FailurePredictStatus -ErrorAction SilentlyContinue | ForEach-Object {
  [pscustomobject]@{ instance = $_.InstanceName; predict_failure = $_.PredictFailure; reason = $_.Reason }
})
[pscustomobject]@{
  elevated                 = $isAdmin
  physical_disks           = $phys
  volumes                  = $vols
  smart_failure_prediction = $smart
  note                     = $(if (-not $isAdmin) { 'Reliability counters and SMART data usually require the agent to run as administrator.' } else { $null })
} | ConvertTo-Json -Depth 4 -Compress
`
