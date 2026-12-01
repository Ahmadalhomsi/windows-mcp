// Command mcpcheck is a smoke test for a running WinMCP Agent. Run it from the
// technician PC to verify a newly deployed agent end-to-end:
//
//	go run ./tools/mcpcheck -url http://100.x.y.z:8765/mcp -token <token>
//	go run ./tools/mcpcheck -url ... -token ... -all      # also run every read tool
//	go run ./tools/mcpcheck -url ... -token ... -call system_info -args '{}'
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

func main() {
	url := flag.String("url", "", "agent MCP URL, e.g. http://100.64.1.2:8765/mcp")
	token := flag.String("token", os.Getenv("WINMCP_TOKEN"), "bearer token (or WINMCP_TOKEN env)")
	all := flag.Bool("all", false, "call every read-only tool with default arguments")
	call := flag.String("call", "", "call a single tool by name")
	args := flag.String("args", "{}", "JSON arguments for -call")
	full := flag.Bool("full", false, "print full output instead of a preview")
	flag.Parse()
	if *url == "" || *token == "" {
		flag.Usage()
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "winmcp-check", Version: "1"}, nil)
	t := &mcp.StreamableClientTransport{
		Endpoint:   *url,
		HTTPClient: &http.Client{Transport: bearer{*token, http.DefaultTransport}},
		MaxRetries: -1,
	}
	start := time.Now()
	sess, err := client.Connect(ctx, t, nil)
	if err != nil {
		fail("connect: %v", err)
	}
	defer sess.Close()
	init := sess.InitializeResult()
	fmt.Printf("connected to %s %s in %s\n", init.ServerInfo.Name, init.ServerInfo.Version, time.Since(start).Round(time.Millisecond))

	list, err := sess.ListTools(ctx, nil)
	if err != nil {
		fail("list tools: %v", err)
	}
	fmt.Printf("%d tools:", len(list.Tools))
	for _, tl := range list.Tools {
		fmt.Printf(" %s", tl.Name)
	}
	fmt.Println()

	run := func(name string, a map[string]any) bool {
		st := time.Now()
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: a})
		d := time.Since(st).Round(time.Millisecond)
		if err != nil {
			fmt.Printf("FAIL %-20s %8s  %v\n", name, d, err)
			return false
		}
		var sb strings.Builder
		for _, c := range res.Content {
			switch c := c.(type) {
			case *mcp.TextContent:
				sb.WriteString(c.Text)
			case *mcp.ImageContent:
				fmt.Fprintf(&sb, "[image %s %d bytes] ", c.MIMEType, len(c.Data))
			}
		}
		out := sb.String()
		status := "ok  "
		if res.IsError {
			status = "ERR "
		}
		if !*full && len(out) > 160 {
			out = strings.ReplaceAll(out[:160], "\n", " ") + "…"
		}
		fmt.Printf("%s %-20s %8s  %s\n", status, name, d, out)
		return !res.IsError
	}

	ok := true
	if *call != "" {
		var a map[string]any
		if err := json.Unmarshal([]byte(*args), &a); err != nil {
			fail("bad -args: %v", err)
		}
		ok = run(*call, a)
	} else if *all {
		for _, tl := range list.Tools {
			if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
				continue
			}
			a := map[string]any{}
			switch tl.Name {
			case "list_directory":
				a["path"] = `%SystemRoot%`
			case "read_file":
				a = map[string]any{"path": `%SystemRoot%\System32\drivers\etc\hosts`, "tail_lines": 5}
			case "find_files":
				a = map[string]any{"root": `%SystemRoot%\Logs`, "pattern": "*.log", "max_results": 5}
			case "registry_read":
				a["path"] = `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`
			case "test_connectivity":
				a = map[string]any{"host": "1.1.1.1", "port": 443, "url": "https://www.microsoft.com"}
			case "get_event_logs":
				a["max_events"] = 3
			}
			ok = run(tl.Name, a) && ok
		}
	} else {
		ok = run("agent_info", nil)
	}
	if !ok {
		os.Exit(1)
	}
}

func fail(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "error: "+f+"\n", a...)
	os.Exit(1)
}
