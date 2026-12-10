//go:build windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/windows"

	"winmcp/internal/firewall"
)

// registerSelfUninstall adds the self_uninstall tool, which removes the agent
// from the PC at the end of a remote support session: firewall rule, process
// and files. An exe cannot delete itself while running, so a detached, hidden
// cmd.exe waits for the process to exit and then deletes the files.
func registerSelfUninstall(s *mcp.Server, env *Env) {
	type in struct {
		KeepLogs bool `json:"keep_logs,omitempty" jsonschema:"default false; keep the config and audit logs on disk for later inspection instead of deleting them"`
	}
	add(s, env, CatModify, &mcp.Tool{
		Name: "self_uninstall",
		Description: "Uninstall the WinMCP agent from this PC: delete the firewall rule, stop the agent and delete its files. " +
			"This ends the session and the connection drops - call it only when the technician explicitly confirms the support session is over. " +
			"When the agent is not elevated the firewall rule cannot be removed; the result then says how to remove it manually.",
	}, func(ctx context.Context, in in) (*mcp.CallToolResult, error) {
		if env.OnExit == nil {
			return nil, errors.New("no exit handler wired: this agent cannot self-uninstall")
		}
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("cannot locate the agent executable: %w", err)
		}
		cfgPath := env.Config.Path()
		logDir := filepath.Join(env.Config.Dir(), "logs")

		var b strings.Builder
		if status, err := firewall.RemoveRule(ctx); err != nil {
			fmt.Fprintf(&b, "firewall rule: could not remove (%v)\n", err)
			fmt.Fprintf(&b, "  remove it manually from an elevated terminal:\n")
			fmt.Fprintf(&b, "  Remove-NetFirewallRule -DisplayName '%s'\n", firewall.RuleName)
		} else if status == "absent" {
			b.WriteString("firewall rule: none existed\n")
		} else {
			b.WriteString("firewall rule: removed\n")
		}

		if err := scheduleSelfDelete(exe, cfgPath, logDir, in.KeepLogs); err != nil {
			return nil, fmt.Errorf("could not schedule file cleanup: %w", err)
		}
		// Stop the agent only after the response has been flushed to the client.
		time.AfterFunc(2*time.Second, env.OnExit)

		b.WriteString("agent: exiting now (this connection will drop)\n")
		if in.KeepLogs {
			fmt.Fprintf(&b, "kept for inspection: %s and %s\n", cfgPath, logDir)
		} else {
			fmt.Fprintf(&b, "deleted in a few seconds: %s, %s and %s\n", exe, cfgPath, logDir)
		}
		return text(b.String()), nil
	})
}

// scheduleSelfDelete starts a detached, hidden cmd.exe that waits for the
// agent to exit and then deletes the agent's files. Plain rmdir (no /s) only
// removes a folder when it is empty, so unrelated files in the same folder
// are never touched.
func scheduleSelfDelete(exe, cfgPath, logDir string, keepLogs bool) error {
	comspec := filepath.Join(os.Getenv("SystemRoot"), `System32\cmd.exe`)
	var b strings.Builder
	b.WriteString(`ping -n 9 127.0.0.1 >nul 2>&1`)                   // ~8s: wait for the agent to exit
	fmt.Fprintf(&b, ` & taskkill /f /pid %d >nul 2>&1`, os.Getpid()) // safety net if it hangs
	fmt.Fprintf(&b, ` & del /f /q "%s" >nul 2>&1`, exe)
	fmt.Fprintf(&b, ` & del /f /q "%s.sha256" >nul 2>&1`, exe)
	if !keepLogs {
		fmt.Fprintf(&b, ` & del /f /q "%s" >nul 2>&1`, cfgPath)
		fmt.Fprintf(&b, ` & rmdir /s /q "%s" >nul 2>&1`, logDir)
	}
	fmt.Fprintf(&b, ` & rmdir "%s" >nul 2>&1`, filepath.Dir(exe))
	fmt.Fprintf(&b, ` & rmdir "%s" >nul 2>&1`, filepath.Dir(cfgPath))

	cmd := exec.Command(comspec)
	// Never inherit the agent's working directory: if it is the install
	// folder, a CWD lock would keep the final rmdir from succeeding.
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.DETACHED_PROCESS,
		CmdLine:       fmt.Sprintf(`"%s" /d /s /c "%s"`, comspec, b.String()),
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // reap; the child outlives this process by design
	return nil
}
