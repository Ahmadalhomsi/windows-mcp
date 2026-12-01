//go:build windows

// Command winmcp-agent is a portable tray application that exposes Windows
// diagnostic tools over MCP (Streamable HTTP) on the NetBird interface, so an
// AI coding agent (opencode, Claude Code, …) on a technician's PC can
// troubleshoot a customer PC remotely.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"time"

	"winmcp/internal/agent"
	"winmcp/internal/audit"
	"winmcp/internal/buildinfo"
	"winmcp/internal/config"
	"winmcp/internal/firewall"
	"winmcp/internal/tray"
	"winmcp/internal/winutil"
)

const instanceName = "WinMCPAgent"

func main() {
	var (
		showVersion   = flag.Bool("version", false, "print version and exit")
		cfgPath       = flag.String("config", "", "config file path (default: next to the exe, or %LOCALAPPDATA%\\WinMCP)")
		headless      = flag.Bool("headless", false, "run without tray icon, logging to the console (for testing)")
		printConn     = flag.Bool("print-connection", false, "print client configuration snippets and exit")
		setupFirewall = flag.Bool("setup-firewall", false, "create the Windows Firewall rule (requires admin) and exit")
		waitInstance  = flag.Bool("wait-instance", false, "wait for a previous instance to exit (used when restarting elevated)")
	)
	flag.Parse()

	cli := *showVersion || *headless || *printConn
	if cli {
		winutil.AttachParentConsole()
	}
	if *showVersion {
		fmt.Println(buildinfo.String())
		return
	}
	winutil.SetDPIAware()

	store, err := config.Load(*cfgPath)
	if err != nil {
		fatal(cli, "Cannot load configuration:\n"+err.Error())
	}
	cfg := store.Get()
	logDir := filepath.Join(store.Dir(), "logs")
	log, closeLog := setupLogging(logDir, *headless)
	defer closeLog()

	exe, _ := os.Executable()

	if *setupFirewall {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := firewall.EnsureRule(ctx, exe, cfg.Port, cfg.AllowedNetworks); err != nil {
			log.Error("firewall setup failed", "err", err)
			winutil.MessageBox(buildinfo.ProductName, "Could not create the firewall rule:\n"+err.Error(), winutil.MBError)
			os.Exit(1)
		}
		log.Info("firewall rule created", "port", cfg.Port)
		winutil.MessageBox(buildinfo.ProductName,
			fmt.Sprintf("Firewall rule \"%s\" created.\nInbound TCP %d is allowed from %v only.", firewall.RuleName, cfg.Port, cfg.AllowedNetworks),
			winutil.MBInfo)
		return
	}

	al, err := audit.New(logDir, cfg.LogRetentionDays)
	if err != nil {
		fatal(cli, "Cannot open log folder:\n"+err.Error())
	}
	defer al.Close()

	a := agent.New(store, al, log)

	if *printConn {
		fmt.Println("# opencode.json")
		fmt.Println(a.OpencodeSnippet())
		fmt.Println("\n# Claude Code")
		fmt.Println(a.ClaudeCodeCommand())
		return
	}

	wait := time.Duration(0)
	if *waitInstance {
		wait = 20 * time.Second
	}
	release, err := winutil.SingleInstance(instanceName, wait)
	if errors.Is(err, winutil.ErrAlreadyRunning) {
		if cli {
			fmt.Fprintln(os.Stderr, "already running")
		} else {
			winutil.MessageBox(buildinfo.ProductName, buildinfo.ProductName+" is already running.\nLook for its icon in the notification area (system tray).", winutil.MBInfo)
		}
		os.Exit(2)
	} else if err != nil {
		fatal(cli, "Single-instance check failed: "+err.Error())
	}
	defer release()

	log.Info("starting", "version", buildinfo.Version, "commit", buildinfo.Commit,
		"elevated", a.Elevated(), "config", store.Path(), "pid", os.Getpid())

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	if a.Elevated() {
		go func() {
			if !firewall.HasRule(ctx, exe, cfg.Port) {
				if err := firewall.EnsureRule(ctx, exe, cfg.Port, cfg.AllowedNetworks); err != nil {
					log.Warn("automatic firewall rule failed", "err", err)
				} else {
					log.Info("firewall rule created automatically")
				}
			}
		}()
	}

	go a.Run(ctx)

	if *headless {
		fmt.Printf("%s running headless. Ctrl+C to stop.\n\n%s\n", buildinfo.String(), a.PlainInfo())
		<-ctx.Done()
		a.Shutdown()
		return
	}

	tray.Run(ctx, tray.Options{
		Agent:  a,
		Config: store,
		Log:    log,
		LogDir: logDir,
		OnElevate: func() error {
			return winutil.RunElevated(exe, []string{"--wait-instance", "--config", store.Path()})
		},
		OnFirewall: func() error {
			c := store.Get()
			if a.Elevated() {
				return firewall.EnsureRule(ctx, exe, c.Port, c.AllowedNetworks)
			}
			return winutil.RunElevated(exe, []string{"--setup-firewall", "--config", store.Path()})
		},
	}, func() {
		cancel()
		a.Shutdown()
		log.Info("stopped")
	})
}

func setupLogging(dir string, console bool) (*slog.Logger, func()) {
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "agent.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 5<<20 {
		os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	var w io.Writer = io.Discard
	if err == nil {
		w = f
		// Go runtime crash traces go to the log file too (GUI apps have no stderr).
		debug.SetCrashOutput(f, debug.CrashOptions{})
	}
	if console {
		w = io.MultiWriter(w, os.Stdout)
	}
	log := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)
	return log, func() {
		if f != nil {
			f.Close()
		}
	}
}

func fatal(cli bool, msg string) {
	if cli {
		fmt.Fprintln(os.Stderr, msg)
	} else {
		winutil.MessageBox(buildinfo.ProductName, msg, winutil.MBError)
	}
	os.Exit(1)
}
