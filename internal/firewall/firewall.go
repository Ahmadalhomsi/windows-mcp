//go:build windows

// Package firewall manages the inbound Windows Firewall rule for the agent.
package firewall

import (
	"context"
	"fmt"
	"strings"
	"time"

	"winmcp/internal/psrun"
)

// RuleName is the display name of the firewall rule.
const RuleName = "WinMCP Agent (NetBird)"

type ruleArgs struct {
	Name    string   `json:"name"`
	Program string   `json:"program"`
	Port    int      `json:"port"`
	Remote  []string `json:"remote"`
}

// HasRule reports whether a rule matching program+port exists (no admin needed).
func HasRule(ctx context.Context, program string, port int) bool {
	out, err := psrun.JSON(ctx, `
$r = Get-NetFirewallRule -DisplayName $A.name -ErrorAction SilentlyContinue | Where-Object Enabled -eq 'True' | Select-Object -First 1
if (-not $r) { 'false'; return }
$app  = $r | Get-NetFirewallApplicationFilter
$port = $r | Get-NetFirewallPortFilter
(($app.Program -eq $A.program) -and ("$($port.LocalPort)" -eq "$($A.port)")).ToString().ToLower()
`, ruleArgs{Name: RuleName, Program: program, Port: port}, 30*time.Second)
	return err == nil && strings.TrimSpace(out) == "true"
}

// EnsureRule (re)creates the inbound allow rule. Requires administrator rights.
func EnsureRule(ctx context.Context, program string, port int, remote []string) error {
	res, err := psrun.Run(ctx, `
$ErrorActionPreference = 'Stop'
Remove-NetFirewallRule -DisplayName $A.name -ErrorAction SilentlyContinue
New-NetFirewallRule -DisplayName $A.name -Direction Inbound -Action Allow -Protocol TCP `+
		`-LocalPort $A.port -RemoteAddress @($A.remote) -Program $A.program -Profile Any `+
		`-Description 'Allows remote diagnostics over NetBird only.' | Out-Null
'ok'
`, ruleArgs{Name: RuleName, Program: program, Port: port, Remote: remote}, time.Minute, 64<<10)
	if err != nil {
		return err
	}
	if strings.TrimSpace(res.Stdout) != "ok" {
		return fmt.Errorf("firewall rule failed: %s", strings.TrimSpace(res.Stderr))
	}
	return nil
}

// RemoveRule deletes the inbound rule and reports what happened: "removed",
// "absent" (no rule existed - not an error) or an error. Like EnsureRule,
// removing requires administrator rights; callers should report a hint for
// manual removal when they are not elevated.
func RemoveRule(ctx context.Context) (string, error) {
	res, err := psrun.Run(ctx, `
$ErrorActionPreference = 'Stop'
$r = Get-NetFirewallRule -DisplayName $A.name -ErrorAction SilentlyContinue
if ($r) { Remove-NetFirewallRule -DisplayName $A.name -ErrorAction Stop; 'removed' } else { 'absent' }
`, ruleArgs{Name: RuleName}, 30*time.Second, 16<<10)
	if err != nil {
		return "", err
	}
	switch status := strings.TrimSpace(res.Stdout); status {
	case "removed", "absent":
		return status, nil
	default:
		return "", fmt.Errorf("%s", strings.TrimSpace(res.Stderr))
	}
}
