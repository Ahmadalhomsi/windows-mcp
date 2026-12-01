# Changelog

All notable changes to this project are documented here.
The format follows [Keep a Changelog](https://keepachangelog.com/) and the project uses [Semantic Versioning](https://semver.org/).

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
