//go:build windows

// Package agent runs the MCP HTTP server bound to the NetBird interface and
// tracks its status for the tray UI.
package agent

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"winmcp/internal/audit"
	"winmcp/internal/buildinfo"
	"winmcp/internal/config"
	"winmcp/internal/netbird"
	"winmcp/internal/tools"
	"winmcp/internal/winutil"
)

// State of the listener.
type State int

const (
	StateStarting State = iota
	StateWaitingNetBird
	StateListening
	StateError
)

func (s State) String() string {
	return [...]string{"Starting", "Waiting for NetBird", "Listening", "Error"}[s]
}

// Status is a snapshot for the UI.
type Status struct {
	State         State
	Addr          string // ip:port when listening
	Interface     string
	Err           string
	Paused        bool
	ReadOnly      bool
	ActiveClients []string // clients seen in the last activeWindow
	LastCall      *audit.Entry
	Calls         int64
}

const (
	activeWindow   = 2 * time.Minute
	reconcileEvery = 5 * time.Second
	maxAuthFails   = 10
	failWindow     = 5 * time.Minute
)

// Agent is the running service.
type Agent struct {
	cfg      *config.Store
	audit    *audit.Logger
	log      *slog.Logger
	elevated bool
	started  time.Time
	handler  http.Handler
	toolsEnv *tools.Env

	paused atomic.Bool

	mu       sync.Mutex
	srv      *http.Server
	addr     string
	iface    string
	state    State
	lastErr  string
	clients  map[string]time.Time
	lastCall *audit.Entry
	calls    int64
	fails    map[string][]time.Time

	changed chan struct{}
	kick    chan struct{}
}

// New builds the agent and its MCP server.
func New(cfg *config.Store, al *audit.Logger, log *slog.Logger) *Agent {
	a := &Agent{
		cfg: cfg, audit: al, log: log,
		elevated: winutil.IsElevated(),
		started:  time.Now(),
		clients:  map[string]time.Time{},
		fails:    map[string][]time.Time{},
		changed:  make(chan struct{}, 1),
		kick:     make(chan struct{}, 1),
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    buildinfo.ShortName,
		Title:   buildinfo.ProductName,
		Version: buildinfo.Version,
	}, &mcp.ServerOptions{
		Instructions: a.instructions(),
		Logger:       log.With("component", "mcp"),
		Capabilities: &mcp.ServerCapabilities{},
	})
	env := &tools.Env{
		Config:     cfg,
		Audit:      al,
		OnCall:     a.onCall,
		Started:    a.started,
		ListenAddr: a.Addr,
		Elevated:   a.elevated,
	}
	tools.Register(server, env)
	a.toolsEnv = env
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{SessionTimeout: time.Hour, Logger: log.With("component", "http")})

	mux := http.NewServeMux()
	mux.Handle("/mcp", a.guard(true, mcpHandler))
	mux.Handle("/healthz", a.guard(false, http.HandlerFunc(a.health)))
	a.handler = mux
	return a
}

func (a *Agent) instructions() string {
	c := a.cfg.Get()
	host, _ := os.Hostname()
	who := "unknown user"
	if u, err := user.Current(); err == nil {
		who = u.Username
	}
	site := ""
	if c.SiteName != "" {
		site = fmt.Sprintf(" (site: %s)", c.SiteName)
	}
	elev := "NOT elevated - admin-only operations (service control, some logs, SMART data) may fail"
	if a.elevated {
		elev = "elevated (administrator)"
	}
	return fmt.Sprintf(`You are connected to the Windows PC %q%s through %s %s over a private NetBird network.
The agent runs as %s, %s. Commands run hidden in Windows PowerShell 5.1; the PC may use a Turkish or other non-English locale.
This is likely a live point-of-sale or business PC with a cashier using it right now. Work like a careful remote support engineer:
1. Start with agent_info, then read-only diagnostics (system_info, crash_summary, get_event_logs, list_services, list_processes, printers, hardware_devices, network_info, read_file).
2. Form a hypothesis from evidence before changing anything.
3. Before any change (kill_process, control_service, write_file, or a run_powershell/run_cmd that modifies state) explain what and why and get the technician's confirmation.
4. Never reboot, log off, shut down, disable networking/NetBird, or delete data without explicit approval - you would lose the connection or disrupt sales.
5. The local user can pause access or switch the agent to read-only mode at any time; a policy error means respect it.
6. self_uninstall removes the agent from this PC entirely (firewall rule, process, files) and drops the connection - call it only when the technician explicitly confirms the support session is over.`,
		host, site, buildinfo.ProductName, buildinfo.Version, who, elev)
}

// Changed is signalled whenever the status changes.
func (a *Agent) Changed() <-chan struct{} { return a.changed }

func (a *Agent) notify() {
	select {
	case a.changed <- struct{}{}:
	default:
	}
}

// Kick forces an immediate reconcile (e.g. after a config change).
func (a *Agent) Kick() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

// Elevated reports whether the agent runs as administrator.
func (a *Agent) Elevated() bool { return a.elevated }

// SetOnExit registers the callback the self_uninstall tool uses to stop the
// agent. Call it after the run context is created; it must be idempotent.
func (a *Agent) SetOnExit(f func()) { a.toolsEnv.OnExit = f }

// Addr returns the current listen address or "".
func (a *Agent) Addr() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.addr
}

// SetPaused blocks or allows all remote requests.
func (a *Agent) SetPaused(p bool) {
	a.paused.Store(p)
	a.log.Info("remote access paused changed", "paused", p)
	a.notify()
}

// Status returns a snapshot.
func (a *Agent) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := Status{
		State: a.state, Addr: a.addr, Interface: a.iface, Err: a.lastErr,
		Paused: a.paused.Load(), ReadOnly: a.cfg.Get().ReadOnly,
		LastCall: a.lastCall, Calls: a.calls,
	}
	for ip, t := range a.clients {
		if time.Since(t) < activeWindow {
			st.ActiveClients = append(st.ActiveClients, ip)
		}
	}
	return st
}

// MCPURL returns the client URL, or "" when not listening.
func (a *Agent) MCPURL() string {
	addr := a.Addr()
	if addr == "" {
		return ""
	}
	return "http://" + addr + "/mcp"
}

func (a *Agent) onCall(e audit.Entry) {
	a.mu.Lock()
	a.lastCall = &e
	a.calls++
	a.mu.Unlock()
	a.log.Info("tool call", "tool", e.Tool, "remote", e.Remote, "ok", e.OK, "ms", e.DurationMS, "error", e.Error)
	a.notify()
}

// Run reconciles the listener until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) {
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		if changed, err := a.cfg.ReloadIfChanged(); err != nil {
			a.log.Error("config reload failed; keeping previous config", "err", err)
		} else if changed {
			a.log.Info("config reloaded from disk")
			a.notify()
		}
		a.reconcile()
		select {
		case <-ctx.Done():
			a.stop()
			return
		case <-t.C:
		case <-a.kick:
		}
	}
}

func (a *Agent) desired() (ip string, iface string) {
	c := a.cfg.Get()
	if c.ListenIP != "" {
		return c.ListenIP, "configured"
	}
	if nb, ok := netbird.Detect(); ok {
		return nb.IP.String(), nb.Name
	}
	return "", ""
}

func (a *Agent) reconcile() {
	ip, iface := a.desired()
	port := a.cfg.Get().Port
	want := ""
	if ip != "" {
		want = net.JoinHostPort(ip, strconv.Itoa(port))
	}

	a.mu.Lock()
	cur, state := a.addr, a.state
	a.mu.Unlock()

	if want == cur && (state == StateListening || (want == "" && state == StateWaitingNetBird)) {
		return
	}
	a.stop()
	if want == "" {
		a.setState(StateWaitingNetBird, "", "", "")
		return
	}

	ln, err := net.Listen("tcp", want)
	if err != nil {
		a.log.Error("listen failed", "addr", want, "err", err)
		a.setState(StateError, "", iface, err.Error())
		return
	}
	srv := &http.Server{
		Handler:           a.handler,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       5 * time.Minute,
		ErrorLog:          slog.NewLogLogger(a.log.Handler(), slog.LevelWarn),
	}
	a.mu.Lock()
	a.srv = srv
	a.mu.Unlock()
	a.setState(StateListening, want, iface, "")
	a.log.Info("listening", "addr", want, "interface", iface)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.log.Error("server stopped", "err", err)
			a.setState(StateError, "", iface, err.Error())
		}
	}()
}

func (a *Agent) setState(s State, addr, iface, errText string) {
	a.mu.Lock()
	a.state, a.addr, a.iface, a.lastErr = s, addr, iface, errText
	a.mu.Unlock()
	a.notify()
}

func (a *Agent) stop() {
	a.mu.Lock()
	srv := a.srv
	a.srv = nil
	a.addr = ""
	a.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			srv.Close()
		}
	}
}

// Shutdown stops the listener.
func (a *Agent) Shutdown() { a.stop() }

// guard enforces source-IP allowlist, pause state, brute-force throttling and bearer auth.
func (a *Agent) guard(requireAuth bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := remoteIP(r)
		cfg := a.cfg.Get()
		if !allowed(ip, cfg.AllowedNetworks) {
			a.log.Warn("rejected source address", "remote", ip)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if a.throttled(ip) {
			http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
			return
		}
		if a.paused.Load() {
			http.Error(w, "remote access is paused by the local user on this PC", http.StatusServiceUnavailable)
			return
		}
		if requireAuth {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(cfg.Token)) != 1 {
				a.recordFail(ip)
				a.log.Warn("authentication failed", "remote", ip, "user_agent", r.UserAgent())
				w.Header().Set("WWW-Authenticate", `Bearer realm="winmcp"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			a.mu.Lock()
			last, seen := a.clients[ip]
			isNew := !seen || time.Since(last) > activeWindow
			a.clients[ip] = time.Now()
			a.mu.Unlock()
			if isNew {
				a.log.Info("client connected", "remote", ip, "user_agent", r.UserAgent())
				a.notify()
			}
		}
		// Overwrite: never trust a client-supplied value.
		r.Header.Set(tools.RemoteHeader, ip)
		next.ServeHTTP(w, r)
	})
}

func (a *Agent) throttled(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	var keep []time.Time
	for _, t := range a.fails[ip] {
		if time.Since(t) < failWindow {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(a.fails, ip)
		return false
	}
	a.fails[ip] = keep
	return len(keep) >= maxAuthFails
}

func (a *Agent) recordFail(ip string) {
	a.mu.Lock()
	a.fails[ip] = append(a.fails[ip], time.Now())
	a.mu.Unlock()
}

func (a *Agent) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"status":  "ok",
		"agent":   buildinfo.ShortName,
		"version": buildinfo.Version,
		"paused":  a.paused.Load(),
	})
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func allowed(ip string, nets []string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, n := range nets {
		if p, err := netip.ParsePrefix(n); err == nil && p.Contains(addr) {
			return true
		}
	}
	return false
}
