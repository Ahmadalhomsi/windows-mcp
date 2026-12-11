# ─────────────────────────────────────────────────────────────────
# WinMCP Agent — silent install / uninstall (run ON the customer PC,
# e.g. in a RustDesk terminal).
#
# CANONICAL COPY lives in the windows-mcp repo (deploy\winmcp-install.ps1,
# same convention as the inPOS sidecar's update-sidecar.ps1 in
# mapos-pos-proxy). After changing it, copy to
# C:\CODE PRJS\mapos-shorts\public\winmcp-install.ps1 and redeploy cp.
#
# INSTALL: downloads winmcp-agent.exe from cp.masoft.com.tr, installs it
# hidden into C:\ProgramData\WinMCP (no tray icon, no window, no Start
# menu entry, no "installed programs" entry; admin-only folder, since it
# holds the token), creates the NetBird-only firewall rule, starts it elevated and prints the MCP URL + token to
# paste into the technician's AI client.
#
# UNINSTALL: same one-liner with -Uninstall (stops the agent, removes the
# firewall rule, deletes the folder). The agent can also remove ITSELF at
# the end of an MCP session: ask the model to call the self_uninstall tool.
#
# One-liner (paste into the customer PowerShell via RustDesk — one line):
#   curl.exe -sL -o $env:TEMP\w.ps1 https://cp.masoft.com.tr/api/download/winmcp-ps1; powershell -NoProfile -ExecutionPolicy Bypass -File $env:TEMP\w.ps1
# Uninstall:
#   curl.exe -sL -o $env:TEMP\w.ps1 https://cp.masoft.com.tr/api/download/winmcp-ps1; powershell -NoProfile -ExecutionPolicy Bypass -File $env:TEMP\w.ps1 -Uninstall
# Options (append before the end of the line):
#   -Site KASA-2            label the PC for the AI (free text)
#   -Token <fleet-token>    if the exe was built with .\build.ps1 -FleetToken
#   -Port 8765              non-default port
#   -InstallDir D:\WinMCP   non-default folder
#
# The download uses curl.exe for the same reason as update-sidecar.ps1:
# Invoke-WebRequest's progress bar crashes inside the RustDesk console with
# "Access denied 0x5 reading the console output buffer". On a PC without
# curl.exe (Win10 older than 1803), this fallback works instead:
#   powershell -NoProfile -c "[Net.ServicePointManager]::SecurityProtocol=[Net.SecurityProtocolType]::Tls12; Set-Variable ProgressPreference SilentlyContinue; iwr https://cp.masoft.com.tr/api/download/winmcp-ps1 -OutFile $env:TEMP\w.ps1 -UseBasicParsing; powershell -NoProfile -ExecutionPolicy Bypass -File $env:TEMP\w.ps1"
#
# UAC: the script needs admin once (firewall rule + ProgramData + elevated
# agent). The consent prompt appears on the CUSTOMER'S screen, NOT in the
# console window - approve it from the MAIN RustDesk remote-control view,
# or let the person at the PC click it. Windows cancels an unapproved
# prompt after ~2 minutes; the installer detects that and says so.
#
# Re-running the installer UPDATES the agent: the existing config (token,
# site, port) is kept, so saved client snippets keep working.
#
# Works on old PowerShell (2.0+) / 32-bit Windows POS PCs:
# WebClient, WMI, netstat, .NET IO for deletes and writes.
# ─────────────────────────────────────────────────────────────────
param(
    [string]$Site = "",
    [string]$Token = "",
    [int]$Port = 0,                 # 0 = keep existing / default 8765
    [string]$InstallDir = "C:\ProgramData\WinMCP",
    [string]$ExeUrl = "https://cp.masoft.com.tr/api/download/winmcp",
    [switch]$Uninstall,
    [string]$LogFile = ""            # internal: transcript for the elevated relaunch
)

$ErrorActionPreference = "Stop"
$exeName = "winmcp-agent.exe"
$fwRuleName = "WinMCP Agent (NetBird)"

function Step($msg) { Write-Host ("==> " + $msg) -ForegroundColor Cyan }

function Fail($msg) {
    Write-Host ""
    Write-Host ("ERROR: " + $msg) -ForegroundColor Red
    Stop-Log 1
    exit 1
}

# Transcript (elevated runs): the outer console can't see the elevated
# window's output — with -LogFile the outer run reads it back afterwards.
# PS 5.1 quirk: Start-Process -Verb RunAs -Wait does NOT reliably wait, so
# the elevated run signals completion with a <log>.done marker (holding its
# exit code) that the outer run polls for.
function Stop-Log([int]$exitCode = 0) {
    if ($LogFile) {
        try { Stop-Transcript | Out-Null } catch { }
        try { [IO.File]::WriteAllText($LogFile + ".done", [string]$exitCode) } catch { }
    }
}
if ($LogFile) {
    try { Start-Transcript -Path $LogFile -Force | Out-Null } catch { $LogFile = "" }
}

# ── 1. Elevate (hidden) if needed ────────────────────────────────
# ProgramData, the firewall rule and an elevated agent (full diagnostics)
# all need admin. One UAC prompt may appear once; with UAC off (most POS
# PCs) or an already elevated terminal, nothing shows at all.
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) {
    Step "Relaunching elevated (hidden)"
    Write-Host "  A UAC prompt (Evet/Yes) is about to appear on the CUSTOMER'S screen." -ForegroundColor Yellow
    Write-Host "  It is NOT shown in this console - approve it in the MAIN RustDesk" -ForegroundColor Yellow
    Write-Host "  remote-control window, or let the person at the PC click it (if the" -ForegroundColor Yellow
    Write-Host "  user is not an admin, it asks for admin credentials)." -ForegroundColor Yellow
    $elevLog = Join-Path $env:TEMP ("winmcp-" + [Guid]::NewGuid().ToString("N").Substring(0, 8) + ".log")
    $splat = ""
    if ($Site)       { $splat += " -Site `"$Site`"" }
    if ($Token)      { $splat += " -Token `"$Token`"" }
    if ($Port -gt 0) { $splat += " -Port $Port" }
    if ($InstallDir) { $splat += " -InstallDir `"$InstallDir`"" }
    if ($Uninstall)  { $splat += " -Uninstall" }
    $argList = ("-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"" + $MyInvocation.MyCommand.Path + "`"" + $splat + " -LogFile `"" + $elevLog + "`"")
    try {
        Start-Process powershell.exe -Verb RunAs -ArgumentList $argList | Out-Null
    } catch {
        Fail "elevation was refused - the firewall rule and ProgramData need admin rights"
    }

    # Wait for the <log>.done marker. Print progress so this never looks
    # stuck, and notice when the UAC prompt was dismissed without approval
    # (Windows auto-cancels it after ~2 minutes) instead of polling blind
    # for the full 5 minutes.
    $doneFile = $elevLog + ".done"
    $deadline = (Get-Date).AddMinutes(5)
    $elapsed = 0
    $verdict = "timeout"
    while ($true) {
        if (Test-Path $doneFile) { $verdict = "done"; break }
        Start-Sleep -Seconds 3
        $elapsed += 3
        if (($elapsed % 15) -eq 0) { Write-Host ("  waiting (" + $elapsed + "s)...") }
        if ((Get-Date) -gt $deadline) { break }
        if ($elapsed -gt 135) {
            $promptUp = $false
            try { $promptUp = @(Get-Process -Name consent -ErrorAction SilentlyContinue).Count -gt 0 } catch { }
            if (-not $promptUp) {
                $elevRunning = $false
                try {
                    $elevRunning = (@(Get-WmiObject Win32_Process -Filter "Name='powershell.exe'" -ErrorAction SilentlyContinue) | Where-Object {
                        ("" + $_.CommandLine) -match [regex]::Escape($elevLog)
                    }).Count -gt 0
                } catch { }
                if (-not $elevRunning) { $verdict = "uac-missed"; break }
            }
        }
    }

    $elevExit = 1
    if ($verdict -eq "done") {
        try { $elevExit = [int]([IO.File]::ReadAllText($doneFile).Trim()) } catch { }
        Write-Host ""
        Write-Host ("--- elevated run finished (exit code " + $elevExit + ") ---")
        try {
            if (Test-Path $elevLog) {
                Get-Content $elevLog -ErrorAction SilentlyContinue | ForEach-Object { Write-Host $_ }
                try { [IO.File]::Delete($elevLog) } catch { }
            }
        } catch { }
    } else {
        Write-Host ""
        Write-Host "ERROR: the elevated (admin) run did not complete - nothing was installed." -ForegroundColor Red
        if ($verdict -eq "uac-missed") {
            Write-Host "The UAC prompt (Evet/Yes) was never approved: Windows cancels it after ~2" -ForegroundColor Red
            Write-Host "minutes, and it shows on the customer's desktop / the MAIN RustDesk view -" -ForegroundColor Red
            Write-Host "not in this console window. Re-run the command and approve the prompt." -ForegroundColor Red
        } else {
            Write-Host "It did not signal completion within 5 minutes (slow download?). It may" -ForegroundColor Red
            Write-Host "still be running in the background - wait a moment, then re-run the" -ForegroundColor Red
            Write-Host "command (it is safe: it stops and replaces whatever it finds)." -ForegroundColor Red
        }
    }
    try { if (Test-Path $doneFile) { [IO.File]::Delete($doneFile) } } catch { }
    Stop-Log $elevExit
    exit $elevExit
}

# ── helpers ──────────────────────────────────────────────────────
function Stop-Agent() {
    $dirPrefix = $InstallDir.TrimEnd("\") + "\"
    $procs = @()
    try {
        $procs = @(Get-WmiObject Win32_Process -Filter "Name='$exeName'" -ErrorAction SilentlyContinue | Where-Object {
            -not $_.ExecutablePath -or $_.ExecutablePath.ToLower().StartsWith($dirPrefix.ToLower())
        })
    } catch { }
    foreach ($p in $procs) {
        Write-Host ("Stopping agent (PID " + $p.ProcessId + ")")
        Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
    }
    if ($procs.Count -gt 0) {
        $deadline = (Get-Date).AddSeconds(10)
        do {
            Start-Sleep -Milliseconds 500
            $left = @(Get-Process -Name "winmcp-agent" -ErrorAction SilentlyContinue)
        } until ($left.Count -eq 0 -or (Get-Date) -gt $deadline)
    }
    # backstop: a single agent per PC, wherever it lives
    try { Stop-Process -Name "winmcp-agent" -Force -ErrorAction SilentlyContinue } catch { }
    Start-Sleep -Milliseconds 500
}

# NetBird overlay address (100.64.0.0/10), preferring wt0/"netbird"
# interfaces — mirrors the agent's own detection. Pure .NET, works on
# old PowerShell and needs no admin.
function Get-OverlayIP() {
    $best = $null; $fallback = $null
    $nics = @()
    try { $nics = [Net.NetworkInformation.NetworkInterface]::GetAllNetworkInterfaces() } catch { }
    foreach ($nic in $nics) {
        try {
            if ($nic.OperationalStatus -ne [Net.NetworkInformation.OperationalStatus]::Up) { continue }
            foreach ($ua in $nic.GetIPProperties().UnicastAddresses) {
                $ip = $ua.Address
                if ($ip.AddressFamily -ne [Net.Sockets.AddressFamily]::InterNetwork) { continue }
                $b = $ip.GetAddressBytes()
                if ($b[0] -ne 100 -or $b[1] -lt 64 -or $b[1] -gt 127) { continue }
                $found = @{ Ip = $ip.ToString(); Name = $nic.Name }
                $n = $nic.Name.ToLower()
                if ($n.StartsWith("wt") -or $n.Contains("netbird")) { $best = $found }
                elseif (-not $fallback) { $fallback = $found }
            }
        } catch { }
    }
    if ($best) { return $best }
    return $fallback
}

function Json-Escape([string]$s) {
    if (-not $s) { return "" }
    return $s.Replace('\', '\\').Replace('"', '\"')
}

# Print a log tail with Write-Host only. NEVER let error output go through
# PowerShell's default formatter: in a RustDesk console it dies with
# "Access is denied 0x5 reading the console output buffer" and hides the
# real message.
function Show-LogTail($path) {
    try {
        if ($path -and (Test-Path $path)) {
            Write-Host ("--- last lines of " + $path + " ---") -ForegroundColor Yellow
            Get-Content $path -Tail 15 -ErrorAction SilentlyContinue | ForEach-Object { Write-Host $_ }
        }
    } catch { }
}

# ── 2. UNINSTALL ─────────────────────────────────────────────────
if ($Uninstall) {
    Step "Stopping the agent"
    Stop-Agent

    Step "Removing the firewall rule"
    try { Remove-NetFirewallRule -DisplayName $fwRuleName -ErrorAction SilentlyContinue } catch { }

    Step "Deleting $InstallDir"
    $norm = $InstallDir.TrimEnd("\")
    if ($norm -match '^[a-zA-Z]:$' -or $norm -eq "" -or $norm -ieq $env:ProgramData -or $norm -ieq $env:windir) {
        Fail "refusing to delete unsafe install dir: $InstallDir"
    }
    if (Test-Path $norm) {
        try { [IO.Directory]::Delete($norm, $true) } catch { Fail ("could not delete " + $norm + ": " + $_.Exception.Message) }
    }
    Write-Host ""
    Write-Host "REMOVED - WinMCP Agent is uninstalled (process, firewall rule, files)." -ForegroundColor Green
    Stop-Log 0
    exit 0
}

# ── 3. Download the exe ──────────────────────────────────────────
Step "Downloading $ExeUrl"
$tmpExe = $null
try {
    try { [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12 } catch {}
    $tmpExe = Join-Path $env:TEMP ("winmcp-agent-" + [Guid]::NewGuid().ToString("N").Substring(0, 8) + ".exe")
    $wc = New-Object System.Net.WebClient
    $wc.DownloadFile($ExeUrl, $tmpExe)
} catch {
    Fail ("download failed: " + $_.Exception.Message)
}

# ── 4. Stop a running agent, place the exe ───────────────────────
Step "Stopping a running agent (if any)"
Stop-Agent

Step "Installing to $InstallDir"
$norm = $InstallDir.TrimEnd("\")
if ($norm -match '^[a-zA-Z]:$' -or $norm -eq "" -or $norm -ieq $env:ProgramData -or $norm -ieq $env:windir) {
    Fail "the install dir must be a dedicated folder: $InstallDir"   # its permissions are replaced below
}
try { [IO.Directory]::CreateDirectory($InstallDir) | Out-Null } catch { }
# The config holds the token of an agent that runs elevated and also listens
# on 127.0.0.1: a standard user who could read it could run commands as admin.
# ProgramData is readable by everyone by default, so allow only SYSTEM and
# Administrators (SIDs: group names are localized on Turkish Windows).
& icacls.exe $InstallDir /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" | Out-Null
if ($LASTEXITCODE -ne 0) { Fail ("could not restrict access to " + $InstallDir) }
$exe = Join-Path $InstallDir $exeName
$tries = 0
while ($true) {
    try {
        [IO.File]::Copy($tmpExe, $exe, $true)
        break
    } catch {
        $tries++
        if ($tries -ge 10) { Fail ("could not replace " + $exe + ": " + $_.Exception.Message) }
        Start-Sleep -Seconds 1
    }
}
try { [IO.File]::Delete($tmpExe) } catch { }
$version = ""
try { $version = (Get-Item $exe).VersionInfo.ProductVersion } catch { }
Write-Host ("Installed: " + $exe + " " + $version)

# ── 5. Config: keep an existing one, create or update as asked ───
$cfgPath = Join-Path $InstallDir "winmcp-agent.json"
$cfgExists = Test-Path $cfgPath
$oldToken = $null; $oldSite = $null; $oldPort = $null
if ($cfgExists) {
    $txt = [IO.File]::ReadAllText($cfgPath)
    $m = [regex]::Match($txt, '"token"\s*:\s*"([^"]+)"');     if ($m.Success) { $oldToken = $m.Groups[1].Value }
    $m = [regex]::Match($txt, '"site_name"\s*:\s*"([^"]*)"'); if ($m.Success) { $oldSite = $m.Groups[1].Value }
    $m = [regex]::Match($txt, '"port"\s*:\s*(\d+)');          if ($m.Success) { $oldPort = [int]$m.Groups[1].Value }
}
# resolution order: explicit param > existing config > default
$finalToken = $Token;      if (-not $finalToken -and $oldToken) { $finalToken = $oldToken }
if (-not $finalToken)      { $finalToken = ([Guid]::NewGuid().ToString("N") + [Guid]::NewGuid().ToString("N")).Substring(0, 32) }
$finalSite = $Site;        if (-not $finalSite -and $oldSite) { $finalSite = $oldSite }
$finalPort = $Port;        if ($finalPort -le 0 -and $oldPort) { $finalPort = $oldPort }
if ($finalPort -le 0)      { $finalPort = 8765 }

if (-not $cfgExists -or $Token -or $Site -or ($Port -gt 0)) {
    $json = (@(
        '{',
        ('  "site_name": "' + (Json-Escape $finalSite) + '",'),
        ('  "port": ' + $finalPort + ','),
        '  "listen_ip": "",',
        ('  "token": "' + $finalToken + '",'),
        '  "allowed_networks": ["100.64.0.0/10"],',
        '  "local_tunnel": true,',
        '  "allow_exec": true,',
        '  "allow_modify": true,',
        '  "allow_screenshot": true,',
        '  "read_only": false,',
        '  "max_exec_timeout_seconds": 600,',
        '  "max_output_kb": 512,',
        '  "log_retention_days": 30',
        '}'
    ) -join "`n") + "`n"
    try { [IO.File]::WriteAllText($cfgPath, $json) } catch { Fail ("could not write " + $cfgPath + ": " + $_.Exception.Message) }
    if ($cfgExists -and -not $Token) {
        Write-Host ("Config updated: " + $cfgPath + "  (token unchanged)")
    } else {
        Write-Host ("Config written: " + $cfgPath)
    }
} else {
    Write-Host ("Config kept: " + $cfgPath)
}

# ── 6. Firewall rule (synchronous, verifiable) ───────────────────
Step "Creating the firewall rule (NetBird-only, TCP $finalPort)"
try {
    $fw = Start-Process -FilePath $exe -ArgumentList @("--setup-firewall", "--silent", "--config", ('"' + $cfgPath + '"')) -Wait -PassThru -WindowStyle Hidden
} catch {
    Fail ("could not run " + $exe + ": " + $_.Exception.Message)
}
if ($fw.ExitCode -ne 0) {
    Show-LogTail (Join-Path $InstallDir "logs\agent.log")
    Fail ("firewall rule failed (exit code " + $fw.ExitCode + ")")
}
Write-Host "Firewall rule ready."

# ── 7. Start the agent (silent, elevated) ────────────────────────
Step "Starting the agent"
# WorkingDirectory: keep the CWD OUT of the install folder so nothing ever
# locks it (self_uninstall deletes the folder at the end of a session).
try {
    Start-Process -FilePath $exe -ArgumentList @("--silent", "--config", ('"' + $cfgPath + '"')) -WorkingDirectory ([IO.Path]::GetTempPath())
} catch {
    Fail ("could not start the agent: " + $_.Exception.Message)
}
Start-Sleep -Seconds 2

# ── 8. Verify it is listening ────────────────────────────────────
$nb = Get-OverlayIP
# The agent also listens on 127.0.0.1 (RustDesk tunnel), so look for the
# NetBird address itself: "some listener on the port" proves nothing about it.
function Test-Listening([string]$ip) {
    $net = (& netstat -ano -p tcp) -join "`n"
    return [regex]::IsMatch($net, ("(?m)^\s*TCP\s+" + [regex]::Escape($ip + ":" + $finalPort) + "\s+\S+\s+LISTENING\s+\d+"))
}
$expectIp = "127.0.0.1"
if ($nb) { $expectIp = $nb.Ip }
$listen = $false
$deadline = (Get-Date).AddSeconds(30)
while ((Get-Date) -lt $deadline -and -not $listen) {
    $listen = (Test-Listening $expectIp) -or (Test-Listening "0.0.0.0")
    if (-not $listen) { Start-Sleep -Milliseconds 900 }
}
$tunnel = (Test-Listening "127.0.0.1") -or (Test-Listening "0.0.0.0")

if ($nb -and $listen) {
    Write-Host ("Agent is listening on " + $nb.Ip + ":" + $finalPort + " (NetBird).") -ForegroundColor Green
} elseif ($nb -and $tunnel) {
    Write-Host ("The agent listens on 127.0.0.1 only, NOT on NetBird (" + $nb.Ip + ").") -ForegroundColor Yellow
    Write-Host ("Check `"listen_ip`" in " + $cfgPath + " - it should be empty.") -ForegroundColor Yellow
} elseif ($nb) {
    Show-LogTail (Join-Path $InstallDir "logs\agent.log")
    Fail ("the agent did not listen on port " + $finalPort + " within 30s (see the log above; is the port already in use?)")
} else {
    Write-Host "NetBird is NOT connected on this PC (no 100.64.0.0/10 address)." -ForegroundColor Yellow
    Write-Host "The agent keeps running and binds automatically once NetBird is up." -ForegroundColor Yellow
    Write-Host ("Find the IP later with:  ipconfig | findstr `"100.`"") -ForegroundColor Yellow
    if ($tunnel) {
        Write-Host "Until then it is reachable through a RustDesk TCP tunnel (see below)." -ForegroundColor Green
    }
}

# ── 9. Connection info for the technician ────────────────────────
$host2 = $env:COMPUTERNAME
$key = "win-" + ([regex]::Replace($host2.ToLower(), "[^a-z0-9]+", "-")).Trim("-")
if ($key -eq "win-") { $key = "win-pc" }
if ($nb) { $url = "http://" + $nb.Ip + ":" + $finalPort + "/mcp" } else { $url = "http://<netbird-ip>:" + $finalPort + "/mcp" }

Write-Host ""
Write-Host "================ WinMCP Agent installed ================" -ForegroundColor Green
Write-Host ("  PC          : " + $host2)
Write-Host ("  Site        : " + $(if ($finalSite) { $finalSite } else { "-" }))
Write-Host ("  Agent       : " + $version + "  (running elevated, hidden)")
if ($nb) { Write-Host ("  NetBird     : " + $nb.Ip + "  (" + $nb.Name + ")") }
Write-Host ("  MCP URL     : " + $url) -ForegroundColor White
Write-Host ("  Token       : " + $finalToken) -ForegroundColor White
if ($tunnel) {
    Write-Host ("  No NetBird? : RustDesk > TCP tunneling: local port 18765, remote host 127.0.0.1, remote port " + $finalPort)
    Write-Host "                then use http://127.0.0.1:18765/mcp with the same token"
}
Write-Host ""
Write-Host "  opencode (opencode.json):"
$ocSnippet = '    "mcp": { "servers": { "' + $key + '": { "type": "remote", "url": "' + $url + '", "oauth": false, "headers": { "Authorization": "Bearer ' + $finalToken + '" } } } }'
Write-Host $ocSnippet
Write-Host ""
Write-Host "  Claude Code:"
$ccCmd = '    claude mcp add --transport http ' + $key + ' ' + $url + ' --header "Authorization: Bearer ' + $finalToken + '"'
Write-Host $ccCmd
Write-Host ""
Write-Host "  When the session is over, uninstall silently:"
Write-Host '    either ask the model to call the self_uninstall tool, or run:'
Write-Host '    curl.exe -sL -o $env:TEMP\w.ps1 https://cp.masoft.com.tr/api/download/winmcp-ps1; powershell -NoProfile -ExecutionPolicy Bypass -File $env:TEMP\w.ps1 -Uninstall'
Write-Host "==========================================================" -ForegroundColor Green

Stop-Log 0
exit 0
