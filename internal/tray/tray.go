//go:build windows

// Package tray shows the agent's status in the Windows notification area and
// gives the local user control (pause, read-only, exit).
package tray

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"fyne.io/systray"
	"github.com/atotto/clipboard"

	"winmcp/internal/agent"
	"winmcp/internal/buildinfo"
	"winmcp/internal/config"
	"winmcp/internal/firewall"
	"winmcp/internal/icon"
	"winmcp/internal/winutil"
)

// Options configures the tray.
type Options struct {
	Agent      *agent.Agent
	Config     *config.Store
	Log        *slog.Logger
	LogDir     string
	OnElevate  func() error // restart elevated; return nil if a new instance was launched
	OnFirewall func() error // add firewall rule (may launch an elevated helper)
}

type ui struct {
	Options
	icons    map[string][]byte
	curIcon  string
	status   *systray.MenuItem
	client   *systray.MenuItem
	last     *systray.MenuItem
	pause    *systray.MenuItem
	readOnly *systray.MenuItem
	elevate  *systray.MenuItem
	fw       *systray.MenuItem
	fwOK     bool
}

// Run blocks until the user exits. onReady is invoked once the tray exists.
func Run(ctx context.Context, o Options, onExit func()) {
	u := &ui{Options: o, icons: map[string][]byte{
		"blue": icon.ICO(icon.Blue), "orange": icon.ICO(icon.Orange),
		"gray": icon.ICO(icon.Gray), "red": icon.ICO(icon.Red),
	}}
	systray.Run(func() { u.ready(ctx) }, onExit)
}

func (u *ui) ready(ctx context.Context) {
	systray.SetIcon(u.icons["gray"])
	u.curIcon = "gray"
	systray.SetTooltip(buildinfo.ProductName)

	title := systray.AddMenuItem(fmt.Sprintf("%s %s", buildinfo.ProductName, buildinfo.Version), "")
	title.Disable()
	u.status = systray.AddMenuItem("Starting…", "")
	u.status.Disable()
	u.client = systray.AddMenuItem("No technician connected", "")
	u.client.Disable()
	u.last = systray.AddMenuItem("Last action: -", "")
	u.last.Disable()
	systray.AddSeparator()

	mInfo := systray.AddMenuItem("Show connection info…", "URL and token a technician needs")
	mCopy := systray.AddMenuItem("Copy connection for", "")
	mCopyOC := mCopy.AddSubMenuItem("opencode (opencode.json)", "")
	mCopyCC := mCopy.AddSubMenuItem("Claude Code (command)", "")
	mCopyRaw := mCopy.AddSubMenuItem("URL + token (plain text)", "")
	systray.AddSeparator()

	cfg := u.Config.Get()
	u.pause = systray.AddMenuItemCheckbox("Pause remote access", "Temporarily block all remote requests", false)
	u.readOnly = systray.AddMenuItemCheckbox("Read-only mode", "Allow only diagnostics; block commands and changes", cfg.ReadOnly)
	systray.AddSeparator()

	if u.Agent.Elevated() {
		u.elevate = systray.AddMenuItem("Running as administrator ✓", "")
		u.elevate.Disable()
	} else {
		u.elevate = systray.AddMenuItem("Restart as administrator…", "Needed for service control, some logs and disk health data")
	}
	u.fw = systray.AddMenuItem("Allow through Windows Firewall…", "Creates an inbound rule limited to NetBird addresses")
	mLogs := systray.AddMenuItem("Open activity logs", "")
	mCfg := systray.AddMenuItem("Open config file", "")
	systray.AddSeparator()
	mExit := systray.AddMenuItem("Exit", "Stop remote support")

	go u.checkFirewall(ctx)
	u.refresh()

	tick := time.NewTicker(5 * time.Second)
	go func() {
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				systray.Quit()
				return
			case <-u.Agent.Changed():
				u.refresh()
			case <-tick.C:
				u.refresh()
			case <-mInfo.ClickedCh:
				go winutil.MessageBox(buildinfo.ProductName+" - connection",
					u.Agent.PlainInfo()+"\n\nUse \"Copy connection for\" in the tray menu to copy a ready-made client config.",
					winutil.MBInfo)
			case <-mCopyOC.ClickedCh:
				u.copy(u.Agent.OpencodeSnippet())
			case <-mCopyCC.ClickedCh:
				u.copy(u.Agent.ClaudeCodeCommand())
			case <-mCopyRaw.ClickedCh:
				u.copy(u.Agent.PlainInfo())
			case <-u.pause.ClickedCh:
				if u.pause.Checked() {
					u.pause.Uncheck()
					u.Agent.SetPaused(false)
				} else {
					u.pause.Check()
					u.Agent.SetPaused(true)
				}
			case <-u.readOnly.ClickedCh:
				ro := !u.readOnly.Checked()
				if err := u.Config.Update(func(c *config.Config) { c.ReadOnly = ro }); err != nil {
					u.Log.Error("save read-only", "err", err)
				}
				u.Log.Info("read-only mode changed", "read_only", ro)
				u.refresh()
			case <-u.elevate.ClickedCh:
				if u.OnElevate != nil {
					if err := u.OnElevate(); err == nil {
						systray.Quit()
						return
					} else {
						u.Log.Warn("elevation cancelled or failed", "err", err)
					}
				}
			case <-u.fw.ClickedCh:
				if u.OnFirewall != nil {
					go func() {
						if err := u.OnFirewall(); err != nil {
							winutil.MessageBox(buildinfo.ProductName, "Firewall rule was not created:\n"+err.Error(), winutil.MBWarn)
						}
						time.Sleep(4 * time.Second)
						u.checkFirewall(ctx)
					}()
				}
			case <-mLogs.ClickedCh:
				winutil.Open(u.LogDir)
			case <-mCfg.ClickedCh:
				winutil.OpenWith("notepad.exe", u.Config.Path())
			case <-mExit.ClickedCh:
				go func() {
					st := u.Agent.Status()
					msg := "Stop the remote support agent?"
					if len(st.ActiveClients) > 0 {
						msg = "A technician is connected right now.\n\n" + msg
					}
					if winutil.MessageBox(buildinfo.ProductName, msg, winutil.MBYesNo|winutil.MBWarn) == winutil.IDYes {
						systray.Quit()
					}
				}()
			}
		}
	}()
}

func (u *ui) copy(s string) {
	if err := clipboard.WriteAll(s); err != nil {
		u.Log.Error("clipboard", "err", err)
		winutil.MessageBox(buildinfo.ProductName, "Could not copy to clipboard: "+err.Error(), winutil.MBError)
	}
}

func (u *ui) checkFirewall(ctx context.Context) {
	exe, _ := os.Executable()
	ok := firewall.HasRule(ctx, exe, u.Config.Get().Port)
	u.fwOK = ok
	if ok {
		u.fw.SetTitle("Windows Firewall rule present ✓")
		u.fw.Disable()
	} else {
		u.fw.SetTitle("Allow through Windows Firewall…")
		u.fw.Enable()
	}
}

func (u *ui) refresh() {
	st := u.Agent.Status()

	var line, color string
	switch {
	case st.Paused:
		line, color = "⏸ Remote access paused", "gray"
	case st.State == agent.StateListening:
		line, color = "● Listening on "+st.Addr, "blue"
	case st.State == agent.StateWaitingNetBird && st.LocalAddr != "":
		line, color = "○ Waiting for NetBird (RustDesk tunnel ready)", "gray"
	case st.State == agent.StateWaitingNetBird:
		line, color = "○ Waiting for NetBird connection…", "gray"
	case st.State == agent.StateError:
		line, color = "✖ Error: "+truncate(st.Err, 60), "red"
	default:
		line, color = "Starting…", "gray"
	}
	if st.ReadOnly && !st.Paused {
		line += "  (read-only)"
	}
	u.status.SetTitle(line)

	if len(st.ActiveClients) > 0 && !st.Paused {
		u.client.SetTitle("Technician connected: " + strings.Join(st.ActiveClients, ", "))
		if color == "blue" || (color == "gray" && st.LocalAddr != "") {
			color = "orange"
		}
	} else {
		u.client.SetTitle("No technician connected")
	}
	if st.LastCall != nil {
		mark := "✓"
		if !st.LastCall.OK {
			mark = "✖"
		}
		u.last.SetTitle(fmt.Sprintf("Last action: %s %s (%s ago)", mark, st.LastCall.Tool, ago(st.LastCall.Time)))
	}
	if st.ReadOnly != u.readOnly.Checked() {
		if st.ReadOnly {
			u.readOnly.Check()
		} else {
			u.readOnly.Uncheck()
		}
	}
	if color != u.curIcon {
		systray.SetIcon(u.icons[color])
		u.curIcon = color
	}

	tip := fmt.Sprintf("%s %s\n%s", buildinfo.ProductName, buildinfo.Version, strings.TrimLeft(line, "●○⏸✖ "))
	if len(st.ActiveClients) > 0 {
		tip += "\nTechnician connected"
	}
	systray.SetTooltip(truncate(tip, 120))
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
