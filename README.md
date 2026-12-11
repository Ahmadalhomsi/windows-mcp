# WinMCP Agent

A portable Windows 10/11 tray app that lets an AI agent on a technician's PC (opencode, Claude Code or any MCP client) diagnose a customer PC over **NetBird**.

```
 Technician PC                          NetBird mesh (WireGuard)               Customer / POS PC
┌──────────────────────┐                                                ┌───────────────────────────┐
│ opencode / Claude    │  HTTP + Bearer token   100.x.y.z:8765/mcp      │ winmcp-agent.exe (tray)   │
│ Code (MCP client)    │ ─────────────────────────────────────────────▶ │  ├ bound to wt0 only      │
└──────────────────────┘                                                │  ├ IP allowlist + token   │
                                                                        │  ├ audit log              │
                                                                        │  └ 23 diagnostic tools    │
                                                                        └───────────────────────────┘
```

- **Portable:** one `.exe`. No installer, no service, no auto-start. Copy it, double-click it, close it when you're done.
- **Visible:** it runs in the tray. The icon colour shows the state, and the user can pause access or switch to read-only mode.
- **Never on LAN or Wi-Fi:** it listens on the NetBird IP, plus `127.0.0.1` so a RustDesk tunnel works when NetBird is down.
- **Versioned:** semantic version embedded in the exe (Explorer → Properties → Details), `--version`, MCP server info and every audit entry.

## Quick start

### 1. Build (technician machine, Go version per go.mod)

```powershell
.\build.ps1                 # -> dist\1.0.0\winmcp-agent.exe (+ .sha256)
.\build.ps1 -Arch 386       # 32-bit build for old POS hardware
```

### 2. Run on the customer PC

**What to copy: only `dist\<version>\winmcp-agent.exe`.** That one file is the whole app. The icon, version info and every tool are built into it, and it creates its config and `logs\` folder on first run. Don't copy the `.sha256` file; it's only there to check the download.

Optional: you can put a prepared `winmcp-agent.json` next to it, for example with `site_name` filled in, or with your own token so you know it in advance. See [winmcp-agent.example.json](winmcp-agent.example.json).

```
C:\Support\                     ← any folder the user can write to
├── winmcp-agent.exe            ← the only file you copy
├── winmcp-agent.json           ← created on first run (or pre-made by you)
└── logs\                       ← created on first run (agent.log, audit-*.jsonl)
```

1. Make sure NetBird is connected on that PC.
2. Copy `winmcp-agent.exe` to a folder, e.g. `C:\Support\`, and double-click it. Avoid `Program Files`: it isn't writable, so the config and logs would go to `%LOCALAPPDATA%\WinMCP\` instead.
3. On first run it creates `winmcp-agent.json` next to the exe, with a random token.
4. Tray icon → **Allow through Windows Firewall…** (asks for admin once).
5. Optional: tray icon → **Restart as administrator…** if you need service control, SMART data or full event logs.

### 3. Connect from the technician PC

Tray icon → **Copy connection for → opencode** (or **Claude Code**). Then paste it:

**opencode** (`opencode.json`):
```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "win-kasa-01": {
        "type": "remote",
        "url": "http://100.95.12.34:8765/mcp",
        "oauth": false,
        "headers": { "Authorization": "Bearer <token>" }
      }
    }
  }
}
```

**Claude Code:**
```
claude mcp add --transport http win-kasa-01 http://100.95.12.34:8765/mcp --header "Authorization: Bearer <token>"
```

To check a new deployment from your own PC:
```powershell
go run ./tools/mcpcheck -url http://100.95.12.34:8765/mcp -token <token> -all
```

### 2b. Silent remote install (RustDesk / one-liner)

For unattended installs over a remote-control session, host the exe and an
installer script on your download server (see `cp.masoft.com.tr` /
`mapos-shorts`):

- `https://cp.masoft.com.tr/api/download/winmcp` → `winmcp-agent.exe`
- `https://cp.masoft.com.tr/api/download/winmcp-ps1` → `winmcp-install.ps1`

Then, in the RustDesk terminal on the customer PC, one line installs it
silently — no window, no tray icon, nothing on the desktop; it runs elevated
from `C:\ProgramData\WinMCP` and prints the MCP URL and token at the end.
Same fleet pattern as the inPOS sidecar updater (`curl.exe`, because iwr's
progress bar crashes in the RustDesk console):

```
curl.exe -sL -o $env:TEMP\w.ps1 https://cp.masoft.com.tr/api/download/winmcp-ps1; powershell -NoProfile -ExecutionPolicy Bypass -File $env:TEMP\w.ps1
```

Paste it at the customer **PowerShell** prompt. One UAC prompt appears — on
the customer's screen (approve it from the main RustDesk remote-control
view, which can click the secure desktop, or let the person at the PC click
it). Windows cancels an unapproved prompt after ~2 minutes; the installer
now announces the prompt, shows a wait counter and reports if it was never
approved. On a PC without `curl.exe` (Win10 < 1803) use this fallback:

```
powershell -NoProfile -c "[Net.ServicePointManager]::SecurityProtocol=[Net.SecurityProtocolType]::Tls12; Set-Variable ProgressPreference SilentlyContinue; iwr https://cp.masoft.com.tr/api/download/winmcp-ps1 -OutFile $env:TEMP\w.ps1 -UseBasicParsing; powershell -NoProfile -ExecutionPolicy Bypass -File $env:TEMP\w.ps1"
```

Options: `-Site KASA-2` (label), `-Token <fleet-token>`, `-Port 8765`,
`-InstallDir D:\WinMCP`. Re-running the same command updates the agent and
keeps the config, so the URL and token stay valid.

When the session is over, either ask the AI to call the `self_uninstall`
tool (it removes the firewall rule, stops the agent and deletes its files),
or run the same one-liner with `-Uninstall`.

Deploy a new version: `.\build.ps1` → copy `dist\<version>\winmcp-agent.exe`
to `public\winmcp-agent.exe` (stable URL) and re-run the installer on the PC.
The installer script's canonical copy is `deploy\winmcp-install.ps1` in this
repo (same convention as the inPOS sidecar's `update-sidecar.ps1`); after
changing it, copy it to `mapos-shorts\public\winmcp-install.ps1` and
redeploy cp.

### 2c. When NetBird is down: RustDesk tunnel

The agent also listens on `127.0.0.1` (`local_tunnel`, on by default), so it
can be reached without NetBird, for example to repair NetBird itself:

1. On the technician PC, open RustDesk, enter the customer's ID and choose **TCP tunneling**.
2. Add local port `18765`, remote host `127.0.0.1`, remote port `8765`, and keep the window open.
3. Use `http://127.0.0.1:18765/mcp` with the PC's usual token.

If the tunnel is refused, enable **Settings → Security → Permissions → Enable
TCP tunneling** in the customer's RustDesk.

## Tray icon

| Colour | Meaning |
|---|---|
| 🔵 Blue | Listening, nobody connected |
| 🟠 Orange | A technician is connected (request in the last 2 minutes) |
| ⚪ Gray | Paused, or waiting for NetBird to come up |
| 🔴 Red | Error (e.g. port already in use). See the menu |

Menu: status line, connected technician IP, last action, show/copy connection info, **Pause remote access**, **Read-only mode**, restart as administrator, firewall rule, open logs, open config, exit (asks to confirm).

## Tools

| Tool | Category | What it does |
|---|---|---|
| `agent_info` | read | Version, host, elevation, effective permissions |
| `system_info` | read | Model/serial/BIOS, Windows build, uptime, pending reboot, CPU/RAM/commit, disks, locale, .NET, antivirus |
| `storage_info` | read | Physical disk health, temperature, wear, errors, SMART prediction |
| `installed_software` | read | Installed programs (64/32-bit, user) |
| `list_processes` | read | CPU %, memory, handles, **hung windows** (`responding=false`), command lines |
| `list_services` | read | State, start mode, account, PID; `problems_only` = Automatic but not running |
| `get_event_logs` | read | Any event log, filtered by level, time, provider, ID or text; `list_logs` to discover logs |
| `crash_summary` | read | App crashes/hangs per program, .NET crashes, BSODs, power loss, WHEA, disk errors, dumps |
| `list_directory`, `read_file`, `find_files` | read | Files: works on locked live logs; handles UTF-16 and ANSI (Windows-1254) |
| `network_info` | read | Adapters, IPs, gateway, DNS, profile, proxy, hosts file, firewall, listening ports |
| `test_connectivity` | read | DNS, ping, TCP port (SQL 1433, printer 9100…), HTTP(S) with TLS certificate expiry |
| `hardware_devices` | read | Device Manager problems, COM port mapping, display adapters, USB/HID devices (native SetupAPI, fast) |
| `printers` | read | Spooler, printer status/errors (offline, no paper, jam), queued jobs, TCP/IP ports |
| `registry_read` | read | Values and subkeys of any key |
| `take_screenshot` | screen | Every display (including a customer-facing second screen), JPEG/PNG |
| `run_powershell`, `run_cmd` | exec | Arbitrary commands: hidden, with timeout, the whole process tree killed on timeout, output capped |
| `kill_process`, `control_service`, `write_file` | modify | State changes (`write_file` keeps a `.bak` backup) |
| `self_uninstall` | modify | End of session: removes the firewall rule, stops the agent and deletes all agent files (the exe deletes itself via a detached cleanup helper) |

The MCP server also sends instructions to the AI: read-only diagnostics first, ask before changing anything, and never reboot or disconnect a live POS without approval.

## Security model

There are several layers. Each one blocks access on its own:

1. **NetBird ACLs** (recommended): add a group `support-techs` and a group `pos-clients`, and allow only `support-techs → pos-clients` on TCP 8765.
2. **Bind address:** the agent listens on the NetBird IP and on `127.0.0.1` only. It is not reachable from the store LAN or Wi-Fi. Anything running on the PC itself can reach `127.0.0.1`, but still needs the token; the silent installer makes `C:\ProgramData\WinMCP` readable by administrators only for that reason. Set `local_tunnel` to `false` to listen on NetBird only.
3. **Windows Firewall rule:** limited to this exe, this port and `allowed_networks`.
4. **Source-IP allowlist** in the agent (`allowed_networks`, default `100.64.0.0/10`, plus loopback while `local_tunnel` is on).
5. **Bearer token**, compared in constant time. After 10 failed attempts, an IP is blocked for 5 minutes.
6. **Local user control:** pause access or switch to read-only mode at any time (tray mode only — in `--silent` mode there is no tray icon, so this layer is absent; the token, NetBird binding, IP allowlist and audit log still apply, and `self_uninstall` / the installer one-liner remove the agent).
7. **Permissions** in the config: `allow_exec`, `allow_modify`, `allow_screenshot`, `read_only`.
8. **Audit trail:** every call (time, client IP, tool, arguments, duration, result) goes to `logs\audit-YYYY-MM-DD.jsonl` and is kept for `log_retention_days`.

Traffic is plain HTTP inside the WireGuard (or RustDesk) tunnel, which already encrypts and authenticates it.

### Per-PC token vs. fleet token

- **Default:** each PC generates its own random token. The technician copies it from the tray when connecting.
- **Fleet token:** `.\build.ps1 -FleetToken <secret>` builds the token into the exe, so every PC uses the same one and you only need the NetBird IP. It is simpler for large fleets, but anyone with the exe has the token. Keep that build private and rely on the NetBird ACLs.

A token in `winmcp-agent.json` always overrides the built-in one.

## Configuration (`winmcp-agent.json`)

The file lives next to the exe. If that folder isn't writable, it goes in `%LOCALAPPDATA%\WinMCP\`. Changes are picked up within 5 seconds, no restart needed. See [winmcp-agent.example.json](winmcp-agent.example.json).

| Key | Default | Description |
|---|---|---|
| `site_name` | `""` | Customer, store or till label, shown to the AI |
| `port` | `8765` | TCP port |
| `listen_ip` | `""` | Empty means auto-detect NetBird (`wt0`, 100.64.0.0/10). Set it to override |
| `token` | random | Bearer token (at least 16 characters) |
| `allowed_networks` | `["100.64.0.0/10"]` | Client CIDRs allowed to connect |
| `local_tunnel` | `true` | Also listen on `127.0.0.1` for a RustDesk TCP tunnel |
| `allow_exec` / `allow_modify` / `allow_screenshot` | `true` | Per-category switches |
| `read_only` | `false` | Allow read tools only (also toggled from the tray) |
| `max_exec_timeout_seconds` | `600` | Upper limit for command timeouts |
| `max_output_kb` | `512` | Output cap per stream |
| `log_retention_days` | `30` | Audit log retention |

## Command line

```
winmcp-agent.exe                    normal tray mode
  --config <path>                   use another config file
  --version                         print version
  --print-connection                print opencode / Claude Code snippets
  --headless                        no tray, log to console (testing)
  --silent                          no tray, no console, no message boxes (background mode; used by the silent installer)
  --setup-firewall                  create the firewall rule (admin) and exit
                                     (combine with --silent to suppress the message boxes)
```

## Versioning and releases

1. Update `VERSION` (semver) and `CHANGELOG.md`.
2. `git commit`, then `git tag v1.1.0`.
3. `.\build.ps1` produces `dist\1.1.0\winmcp-agent.exe` and `.sha256`. The version, commit and build date are embedded. A `-dirty` suffix on the commit means the build came from uncommitted changes.

Replace the exe on a POS PC: exit from the tray, overwrite the file, start it again. The config and logs stay.

## Project layout

```
cmd/winmcp-agent/   entry point (flags, logging, single instance)
internal/agent/     HTTP server, NetBird binding, auth, status, client snippets
internal/tools/     MCP tools (PowerShell scripts take args as JSON via env, never string-interpolated)
internal/tray/      tray UI
internal/execx/     hidden process runner (Job Object tree-kill, output cap, code-page decoding)
internal/psrun/     PowerShell 5.1 runner
internal/config/    portable config with hot reload
internal/audit/     JSONL audit log
internal/netbird/   NetBird interface detection
internal/firewall/  Windows Firewall rule
internal/icon/      generated tray/exe icons
tools/mcpcheck/     smoke-test client
tools/genicon/      regenerates assets/ from internal/icon
assets/             icon.ico (embedded in the exe), icon.png, icon-preview.png
```

## Known limitations

- `take_screenshot` needs an unlocked, logged-in session. It can't capture the lock screen or UAC prompts.
- Without admin rights: service control, SMART and reliability counters, the Security event log and some minidumps aren't available. Use **Restart as administrator** from the tray.
- `run_cmd` output is UTF-8, but some cmd built-ins lose Turkish characters. Prefer `run_powershell` for non-ASCII text.
- NetBird must already be connected. The agent waits (gray icon) and binds automatically once NetBird is up.
