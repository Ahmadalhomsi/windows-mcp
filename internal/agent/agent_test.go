//go:build windows

package agent

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"winmcp/internal/audit"
	"winmcp/internal/config"
	"winmcp/internal/netbird"
)

// primaryIP stands in for the NetBird address, so tests don't depend on NetBird.
const primaryIP = "127.0.0.2"

func newTestAgent(t *testing.T, fn func(*config.Config)) *Agent {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	dir := t.TempDir()
	store, err := config.Load(filepath.Join(dir, config.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(c *config.Config) {
		c.Port, c.ListenIP = port, primaryIP
		fn(c)
	}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	al, err := audit.New(filepath.Join(dir, "logs"), 1)
	if err != nil {
		t.Fatal(err)
	}
	a := New(store, al, log)
	t.Cleanup(func() { a.Shutdown(); al.Close() })
	return a
}

// status returns the HTTP status of path on ip, or 0 when nothing listens there.
func status(t *testing.T, a *Agent, ip, path string) int {
	t.Helper()
	c := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := c.Get("http://" + net.JoinHostPort(ip, strconv.Itoa(a.cfg.Get().Port)) + path)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

func expect(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got HTTP %d, want %d", what, got, want)
	}
}

func TestLocalTunnelListener(t *testing.T) {
	a := newTestAgent(t, func(*config.Config) {})
	a.reconcileAll()
	expect(t, "primary", status(t, a, primaryIP, "/healthz"), 200)
	expect(t, "local", status(t, a, loopbackIP, "/healthz"), 200)
	expect(t, "local without token", status(t, a, loopbackIP, "/mcp"), 401)

	// listen_ip moves onto 127.0.0.1 and back: no port conflict either way.
	for _, ip := range []string{loopbackIP, primaryIP} {
		if err := a.cfg.Update(func(c *config.Config) { c.ListenIP = ip }); err != nil {
			t.Fatal(err)
		}
		a.reconcileAll()
		if st := a.Status(); st.State != StateListening {
			t.Fatalf("listen_ip %s: state %s (%s)", ip, st.State, st.Err)
		}
		expect(t, "local with listen_ip "+ip, status(t, a, loopbackIP, "/healthz"), 200)
	}
	expect(t, "primary again", status(t, a, primaryIP, "/healthz"), 200)
}

func TestLocalTunnelWhileNetBirdDown(t *testing.T) {
	up := false
	detectNetBird = func() (netbird.Interface, bool) {
		return netbird.Interface{Name: "wt0", IP: netip.MustParseAddr(primaryIP)}, up
	}
	t.Cleanup(func() { detectNetBird = netbird.Detect })

	a := newTestAgent(t, func(c *config.Config) { c.ListenIP = "" })
	for _, up = range []bool{false, true, false} {
		a.reconcileAll()
		want, primary := StateWaitingNetBird, 0
		if up {
			want, primary = StateListening, 200
		}
		if st := a.Status(); st.State != want || st.LocalAddr == "" {
			t.Errorf("NetBird up=%v: state %s, LocalAddr %q", up, st.State, st.LocalAddr)
		}
		expect(t, "primary", status(t, a, primaryIP, "/healthz"), primary)
		expect(t, "local", status(t, a, loopbackIP, "/healthz"), 200)
	}
}

func TestLocalTunnelDisabled(t *testing.T) {
	a := newTestAgent(t, func(c *config.Config) { c.LocalTunnel = false })
	a.reconcileAll()
	expect(t, "local", status(t, a, loopbackIP, "/healthz"), 0)
	expect(t, "loopback source", status(t, a, primaryIP, "/healthz"), 403)
}

func TestLocalTunnelRetriesWhenPortBusy(t *testing.T) {
	a := newTestAgent(t, func(*config.Config) {})
	busy, err := net.Listen("tcp", net.JoinHostPort(loopbackIP, strconv.Itoa(a.cfg.Get().Port)))
	if err != nil {
		t.Fatal(err)
	}
	a.reconcileAll()
	expect(t, "primary", status(t, a, primaryIP, "/healthz"), 200)
	if st := a.Status(); st.LocalAddr != "" {
		t.Errorf("LocalAddr = %q while the port is taken", st.LocalAddr)
	}
	busy.Close()
	a.reconcileAll()
	expect(t, "local after retry", status(t, a, loopbackIP, "/healthz"), 200)
}
