//go:build windows

// Package tools implements the MCP diagnostic tools exposed by the agent.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"winmcp/internal/audit"
	"winmcp/internal/config"
	"winmcp/internal/psrun"
)

// Category groups tools for permission checks.
type Category string

const (
	CatRead   Category = "read"   // safe, read-only diagnostics
	CatExec   Category = "exec"   // arbitrary command execution
	CatModify Category = "modify" // changes system state
	CatScreen Category = "screen" // captures the user's screen
)

// RemoteHeader carries the verified client IP from the HTTP layer to tools.
// The HTTP middleware overwrites any client-supplied value.
const RemoteHeader = "X-Winmcp-Remote"

// Env is the shared state tools need.
type Env struct {
	Config     *config.Store
	Audit      *audit.Logger
	OnCall     func(audit.Entry) // optional hook (tray activity indicator)
	Started    time.Time
	ListenAddr func() string
	Elevated   bool
	// OnExit, when set, is invoked by self_uninstall to stop the agent
	// (wired by cmd/winmcp-agent). It must be safe to call from any goroutine.
	OnExit func()
}

// ErrPolicy is returned when a tool is disabled on this PC.
var ErrPolicy = errors.New("disabled by policy on this PC")

func (e *Env) check(cat Category) error {
	c := e.Config.Get()
	if cat == CatRead {
		return nil
	}
	if c.ReadOnly {
		return fmt.Errorf("%w: the agent is in read-only mode (the local user can switch it off from the tray icon)", ErrPolicy)
	}
	switch cat {
	case CatExec:
		if !c.AllowExec {
			return fmt.Errorf("%w: command execution is disabled (allow_exec=false)", ErrPolicy)
		}
	case CatModify:
		if !c.AllowModify {
			return fmt.Errorf("%w: system changes are disabled (allow_modify=false)", ErrPolicy)
		}
	case CatScreen:
		if !c.AllowScreenshot {
			return fmt.Errorf("%w: screenshots are disabled (allow_screenshot=false)", ErrPolicy)
		}
	}
	return nil
}

// Handler is the signature every tool implements.
type Handler[In any] func(ctx context.Context, in In) (*mcp.CallToolResult, error)

// add registers a tool, wrapping it with policy checks, panic recovery and auditing.
func add[In any](s *mcp.Server, env *Env, cat Category, t *mcp.Tool, h Handler[In]) {
	if t.Annotations == nil {
		t.Annotations = &mcp.ToolAnnotations{}
	}
	t.Annotations.ReadOnlyHint = cat == CatRead || cat == CatScreen
	if cat == CatModify || cat == CatExec {
		yes := true
		t.Annotations.DestructiveHint = &yes
	}
	mcp.AddTool(s, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		entry := audit.Entry{Time: start, Tool: t.Name}
		if req != nil && req.Extra != nil && req.Extra.Header != nil {
			entry.Remote = req.Extra.Header.Get(RemoteHeader)
			entry.Client = req.Extra.Header.Get("User-Agent")
		}
		if b, err := json.Marshal(in); err == nil {
			entry.Args = string(b)
		}

		var result *mcp.CallToolResult
		err := env.check(cat)
		if err == nil {
			result, err = safeCall(ctx, h, in)
		}

		entry.DurationMS = time.Since(start).Milliseconds()
		entry.OK = err == nil && (result == nil || !result.IsError)
		if err != nil {
			entry.Error = err.Error()
		}
		if env.Audit != nil {
			env.Audit.Record(entry)
		}
		if env.OnCall != nil {
			env.OnCall(entry)
		}
		if err == nil && result == nil {
			result = text("(no output)")
		}
		return result, nil, err
	})
}

func safeCall[In any](ctx context.Context, h Handler[In], in In) (res *mcp.CallToolResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal error: %v\n%s", r, debug.Stack())
		}
	}()
	return h(ctx, in)
}

// text returns a plain-text tool result.
func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// jsonResult marshals v as the tool result.
func jsonResult(v any) (*mcp.CallToolResult, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return text(string(b)), nil
}

// ps runs a PowerShell script that prints JSON and returns it as the result.
func ps(ctx context.Context, script string, args any, timeout time.Duration) (*mcp.CallToolResult, error) {
	out, err := psrun.JSON(ctx, script, args, timeout)
	if err != nil {
		return nil, err
	}
	return text(out), nil
}

// clamp bounds v to [lo, hi], using def when v is zero.
func clamp(v, def, lo, hi int) int {
	if v == 0 {
		v = def
	}
	return max(lo, min(v, hi))
}

// likePattern turns "pos" into "*pos*" for PowerShell -like, keeping explicit wildcards.
func likePattern(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "*?") {
		return s
	}
	return "*" + s + "*"
}

// Register adds every tool to the server.
func Register(s *mcp.Server, env *Env) {
	registerSystem(s, env)
	registerProcesses(s, env)
	registerServices(s, env)
	registerEvents(s, env)
	registerFiles(s, env)
	registerNetwork(s, env)
	registerHardware(s, env)
	registerRegistry(s, env)
	registerExec(s, env)
	registerScreenshot(s, env)
	registerSelfUninstall(s, env)
}
