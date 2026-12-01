//go:build windows

package tools

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"winmcp/internal/execx"
)

func registerNetwork(s *mcp.Server, env *Env) {
	type netIn struct {
		IncludeConnections bool `json:"include_connections,omitempty" jsonschema:"also list listening TCP ports and established connections with owning process"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "network_info",
		Description: "Network configuration: adapters and link speed, IPv4 addresses, default gateways, DNS servers, network profile (Public/Private/Domain), proxy settings, hosts-file entries and firewall profiles. Optionally listening ports and connections.",
	}, func(ctx context.Context, in netIn) (*mcp.CallToolResult, error) {
		return ps(ctx, scriptNetwork, in, 90*time.Second)
	})

	type testIn struct {
		Host string `json:"host,omitempty" jsonschema:"hostname or IP to test (DNS, ping, TCP)"`
		Port int    `json:"port,omitempty" jsonschema:"TCP port to test on host, e.g. 1433 for SQL Server, 9100 for a network receipt printer"`
		URL  string `json:"url,omitempty" jsonschema:"HTTP(S) URL to request; reports status, latency and TLS certificate validity"`
		Ping *bool  `json:"ping,omitempty" jsonschema:"run ping against host (default true)"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "test_connectivity",
		Description: "Test reachability from this PC: DNS resolution, ICMP ping, TCP port connect, and/or an HTTP(S) request with TLS certificate details.",
	}, func(ctx context.Context, in testIn) (*mcp.CallToolResult, error) {
		if in.Host == "" && in.URL == "" {
			return nil, errors.New("provide host and/or url")
		}
		out := map[string]any{}
		if in.Host != "" {
			out["dns"] = testDNS(ctx, in.Host)
			if in.Ping == nil || *in.Ping {
				out["ping"] = testPing(ctx, in.Host)
			}
			if in.Port > 0 {
				out["tcp"] = testTCP(ctx, in.Host, in.Port)
			}
		}
		if in.URL != "" {
			out["http"] = testHTTP(ctx, in.URL)
		}
		return jsonResult(out)
	})
}

func testDNS(ctx context.Context, host string) map[string]any {
	if ip := net.ParseIP(host); ip != nil {
		return map[string]any{"skipped": "host is an IP address"}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	start := time.Now()
	addrs, err := net.DefaultResolver.LookupHost(ctx, host)
	r := map[string]any{"ms": time.Since(start).Milliseconds()}
	if err != nil {
		r["error"] = err.Error()
	} else {
		r["addresses"] = addrs
	}
	return r
}

func testPing(ctx context.Context, host string) string {
	res, err := execx.Run(ctx, filepath.Join(os.Getenv("SystemRoot"), `System32\PING.EXE`),
		[]string{"-n", "4", "-w", "1500", host}, execx.Options{Timeout: 20 * time.Second})
	if err != nil {
		return "error: " + err.Error()
	}
	return strings.TrimSpace(res.Stdout + res.Stderr)
}

func testTCP(ctx context.Context, host string, port int) map[string]any {
	d := net.Dialer{Timeout: 6 * time.Second}
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	r := map[string]any{"port": port, "ms": time.Since(start).Milliseconds()}
	if err != nil {
		r["open"] = false
		r["error"] = err.Error()
		return r
	}
	r["open"] = true
	r["remote"] = c.RemoteAddr().String()
	c.Close()
	return r
}

func testHTTP(ctx context.Context, url string) map[string]any {
	if !strings.Contains(url, "://") {
		url = "https://" + url
	}
	r := map[string]any{"url": url}
	var certInfo map[string]any
	tr := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSHandshakeTimeout: 10 * time.Second,
		TLSClientConfig: &tls.Config{
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) > 0 {
					c := cs.PeerCertificates[0]
					certInfo = map[string]any{
						"subject":    c.Subject.CommonName,
						"issuer":     c.Issuer.CommonName,
						"not_before": c.NotBefore.Format(time.RFC3339),
						"not_after":  c.NotAfter.Format(time.RFC3339),
						"days_left":  int(time.Until(c.NotAfter).Hours() / 24),
						"dns_names":  c.DNSNames,
					}
				}
				return nil
			},
		},
	}
	client := &http.Client{Transport: tr, Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		r["error"] = err.Error()
		return r
	}
	req.Header.Set("User-Agent", "WinMCP-Agent-ConnectivityTest")
	start := time.Now()
	resp, err := client.Do(req)
	r["ms"] = time.Since(start).Milliseconds()
	if certInfo != nil {
		r["tls_certificate"] = certInfo
	}
	if err != nil {
		r["error"] = err.Error()
		if strings.Contains(err.Error(), "certificate") {
			r["hint"] = fmt.Sprintf("TLS validation failed. Check the PC clock (local time %s) and root certificates.",
				time.Now().Format("2006-01-02 15:04:05 MST"))
		}
		return r
	}
	resp.Body.Close()
	r["status"] = resp.Status
	r["server"] = resp.Header.Get("Server")
	return r
}

const scriptNetwork = `
$adapters = @(Get-NetAdapter -ErrorAction SilentlyContinue | Sort-Object Status, Name | ForEach-Object {
  [pscustomobject]@{ name = $_.Name; description = $_.InterfaceDescription; status = [string]$_.Status; link_speed = $_.LinkSpeed; mac = $_.MacAddress }
})
$ips = @(Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.IPAddress -ne '127.0.0.1' } | ForEach-Object {
  [pscustomobject]@{ interface = $_.InterfaceAlias; ip = $_.IPAddress; prefix = $_.PrefixLength; origin = [string]$_.PrefixOrigin }
})
$routes = @(Get-NetRoute -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue | ForEach-Object {
  [pscustomobject]@{ interface = $_.InterfaceAlias; gateway = $_.NextHop; route_metric = $_.RouteMetric }
})
$dns = @(Get-DnsClientServerAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue | Where-Object { $_.ServerAddresses } | ForEach-Object {
  [pscustomobject]@{ interface = $_.InterfaceAlias; servers = ($_.ServerAddresses -join ', ') }
})
$profiles = @(Get-NetConnectionProfile -ErrorAction SilentlyContinue | ForEach-Object {
  [pscustomobject]@{ interface = $_.InterfaceAlias; network = $_.Name; category = [string]$_.NetworkCategory; ipv4 = [string]$_.IPv4Connectivity }
})
$inet = Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings' -ErrorAction SilentlyContinue
$hosts = @(Get-Content "$env:SystemRoot\System32\drivers\etc\hosts" -ErrorAction SilentlyContinue | Where-Object { $_ -match '^\s*[^#\s]' })
$fw = @(Get-NetFirewallProfile -ErrorAction SilentlyContinue | ForEach-Object { [pscustomobject]@{ profile = $_.Name; enabled = [string]$_.Enabled } })
$r = [ordered]@{
  adapters            = $adapters
  ip_addresses        = $ips
  default_routes      = $routes
  dns_servers         = $dns
  connection_profiles = $profiles
  proxy               = [pscustomobject]@{ enabled = [bool]$inet.ProxyEnable; server = $inet.ProxyServer; auto_config_url = $inet.AutoConfigURL }
  hosts_entries       = $hosts
  firewall_profiles   = $fw
}
if ($A.include_connections) {
  $pn = @{}
  Get-Process | ForEach-Object { $pn[[int]$_.Id] = $_.ProcessName }
  $r.listening = @(Get-NetTCPConnection -State Listen -ErrorAction SilentlyContinue | Sort-Object LocalPort | ForEach-Object {
    [pscustomobject]@{ address = $_.LocalAddress; port = $_.LocalPort; pid = $_.OwningProcess; process = $pn[[int]$_.OwningProcess] }
  })
  $r.established = @(Get-NetTCPConnection -State Established -ErrorAction SilentlyContinue | Where-Object { $_.RemoteAddress -ne '127.0.0.1' -and $_.RemoteAddress -ne '::1' } | Select-Object -First 200 | ForEach-Object {
    [pscustomobject]@{ local = "$($_.LocalAddress):$($_.LocalPort)"; remote = "$($_.RemoteAddress):$($_.RemotePort)"; pid = $_.OwningProcess; process = $pn[[int]$_.OwningProcess] }
  })
}
[pscustomobject]$r | ConvertTo-Json -Depth 4 -Compress
`
