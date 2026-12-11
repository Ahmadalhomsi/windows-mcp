//go:build windows

package agent

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// ServerKey is the MCP server name suggested for client configs, e.g. "win-kasa-01".
func (a *Agent) ServerKey() string {
	host, _ := os.Hostname()
	name := strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(host), "-"), "-")
	if name == "" {
		name = "pc"
	}
	return "win-" + name
}

// OpencodeSnippet returns an opencode.json fragment for this PC.
func (a *Agent) OpencodeSnippet() string {
	cfg := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"mcp": map[string]any{
			"servers": map[string]any{
				a.ServerKey(): map[string]any{
					"type":    "remote",
					"url":     a.urlOrPlaceholder(),
					"oauth":   false,
					"headers": map[string]string{"Authorization": "Bearer " + a.cfg.Get().Token},
				},
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return string(b)
}

// ClaudeCodeCommand returns a `claude mcp add` command line for this PC.
func (a *Agent) ClaudeCodeCommand() string {
	return fmt.Sprintf(`claude mcp add --transport http %s %s --header "Authorization: Bearer %s"`,
		a.ServerKey(), a.urlOrPlaceholder(), a.cfg.Get().Token)
}

// PlainInfo returns a human readable connection summary.
func (a *Agent) PlainInfo() string {
	host, _ := os.Hostname()
	c := a.cfg.Get()
	site := c.SiteName
	if site == "" {
		site = "-"
	}
	info := fmt.Sprintf("PC: %s\nSite: %s\nMCP URL: %s\nAuthorization: Bearer %s",
		host, site, a.urlOrPlaceholder(), c.Token)
	if c.LocalTunnel {
		info += fmt.Sprintf("\nWithout NetBird: RustDesk TCP tunnel to remote host %s, remote port %d", loopbackIP, c.Port)
	}
	return info
}

func (a *Agent) urlOrPlaceholder() string {
	if u := a.MCPURL(); u != "" {
		return u
	}
	if ip, _ := a.desired(); ip != "" {
		return fmt.Sprintf("http://%s/mcp", net.JoinHostPort(ip, strconv.Itoa(a.cfg.Get().Port)))
	}
	return fmt.Sprintf("http://<netbird-ip>:%d/mcp", a.cfg.Get().Port)
}
