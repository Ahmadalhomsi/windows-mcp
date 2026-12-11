# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/) and the project uses [Semantic Versioning](https://semver.org/).

## [1.2.0] - 2026-12-11

### Added
- RustDesk tunnel fallback: the agent also listens on `127.0.0.1` (`local_tunnel`, default `true`, also for existing configs), so it stays reachable through a RustDesk TCP tunnel while NetBird is down. The token is still required, and nothing is exposed on LAN or Wi-Fi. The tray and the connection info show when the tunnel is available.

### Fixed
- Silent installer: the firewall step started the agent instead of running `--setup-firewall`, and waited for it forever.
- Silent installer: the final check looks for the NetBird address instead of any listener on the port.

### Security
- Silent installer: `C:\ProgramData\WinMCP` is now readable by SYSTEM and Administrators only. Before, any user of the PC could read the token. Re-running the installer fixes existing installs.

## [1.1.0] - 2026-12-10

### Added
- `--silent` mode: background agent with no tray icon, no console output and no message boxes, for unattended installs (e.g. over RustDesk). Output goes to `logs\agent.log` only; the process runs until killed or until `self_uninstall` stops it.
- `self_uninstall` tool (23rd): removes the firewall rule, stops the agent and deletes all agent files at the end of a remote session. The exe cannot delete itself while running, so a detached hidden `cmd.exe` waits for the exit and cleans up; plain `rmdir` (no `/s`) only removes folders it emptied, so unrelated files next to the exe are never touched.
- `firewall.RemoveRule` (used by `self_uninstall`; reports "removed" vs "absent").
- Silent remote install workflow: `deploy\winmcp-install.ps1` (canonical copy; served at `cp.masoft.com.tr`) with stable unversioned download URLs — one-line install via `curl.exe` (the inPOS-updater pattern: iwr's progress bar crashes in RustDesk consoles), update-in-place (config/token kept) and `-Uninstall`.
- `--setup-firewall` combined with `--silent` suppresses the success/error message boxes (exit code only), so installer scripts can check the outcome.

### Changed
- The MCP server instructions now tell the client to call `self_uninstall` only on the technician's explicit confirmation.

## [1.0.0] - 2026-12-01

### Added
- Portable tray agent (single `.exe`, no installer, no auto-start).
- MCP Streamable HTTP server bound only to the NetBird interface (auto-detected, re-binds when NetBird reconnects or the IP changes).
- Security: bearer token, source-IP allowlist (default `100.64.0.0/10`), brute-force throttling, pause switch, read-only mode, per-category permissions.
- Audit log of every tool call (`logs/audit-YYYY-MM-DD.jsonl`) and agent log (`logs/agent.log`).
- 22 tools: `agent_info`, `system_info`, `storage_info`, `installed_software`, `list_processes`, `kill_process`,
  `list_services`, `control_service`, `get_event_logs`, `crash_summary`, `list_directory`, `read_file`, `write_file`,
  `find_files`, `network_info`, `test_connectivity`, `hardware_devices`, `printers`, `registry_read`,
  `run_powershell`, `run_cmd`, `take_screenshot`.
- Tray menu: status, connected technician, last action, copy client config (opencode / Claude Code), restart as admin, firewall rule, logs, config.
- Build script with embedded version info, icon, SHA-256 and optional fleet token; `mcpcheck` smoke-test client.
- App icon (monitor with diagnostic pulse) in `assets/`, also used by the tray in status colours.
