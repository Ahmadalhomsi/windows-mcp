//go:build windows

// Package execx runs child processes hidden, with a timeout that kills the
// whole process tree (via a Job Object) and bounded output capture.
package execx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Options controls a Run call.
type Options struct {
	Dir       string
	Env       []string // extra KEY=VALUE entries appended to the agent's environment
	Timeout   time.Duration
	MaxOutput int // bytes per stream; 0 = 256 KiB
	// RawCmdLine, when set, is passed to CreateProcess verbatim instead of
	// quoting args (needed for cmd.exe, which has its own quoting rules).
	RawCmdLine string
}

// Result is the outcome of a Run call.
type Result struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

// Run executes name with args and waits for it to finish.
func Run(ctx context.Context, name string, args []string, o Options) (Result, error) {
	if o.Timeout <= 0 {
		o.Timeout = 60 * time.Second
	}
	if o.MaxOutput <= 0 {
		o.MaxOutput = 256 << 10
	}
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()

	job, err := newJob()
	if err != nil {
		return Result{}, err
	}
	defer windows.CloseHandle(job)

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = o.Dir
	cmd.Env = append(os.Environ(), o.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
		CmdLine:       o.RawCmdLine,
	}
	stdout := newCapture(o.MaxOutput)
	stderr := newCapture(o.MaxOutput)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Cancel = func() error {
		// Kill the entire tree, not just the direct child.
		windows.TerminateJobObject(job, 1)
		return nil
	}
	// Don't hang forever if a grandchild keeps our pipes open.
	cmd.WaitDelay = 3 * time.Second

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
		windows.AssignProcessToJobObject(job, h)
		windows.CloseHandle(h)
	}
	waitErr := cmd.Wait()

	res := Result{
		Stdout:     decode(stdout.Bytes()),
		Stderr:     decode(stderr.Bytes()),
		DurationMS: time.Since(start).Milliseconds(),
		Truncated:  stdout.truncated || stderr.truncated,
		TimedOut:   errors.Is(ctx.Err(), context.DeadlineExceeded),
	}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) && !res.TimedOut && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return res, waitErr
	}
	return res, nil
}

func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	// Allow children to break away (e.g. Start-Process launching the POS app),
	// so only a timeout/cancel kills the tree; normal exit leaves them running.
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return job, nil
}

// capture keeps the head and tail of a stream when it exceeds max bytes.
type capture struct {
	max       int
	head      []byte
	tail      []byte // ring buffer
	tailPos   int
	tailFull  bool
	tailTotal int
	truncated bool
}

func newCapture(max int) *capture {
	return &capture{max: max}
}

func (c *capture) headMax() int { return c.max * 3 / 4 }
func (c *capture) tailMax() int { return c.max - c.headMax() }

func (c *capture) Write(p []byte) (int, error) {
	n := len(p)
	if room := c.headMax() - len(c.head); room > 0 {
		k := min(room, len(p))
		c.head = append(c.head, p[:k]...)
		p = p[k:]
	}
	if len(p) == 0 {
		return n, nil
	}
	if c.tail == nil {
		c.tail = make([]byte, c.tailMax())
	}
	c.tailTotal += len(p)
	if c.tailTotal > len(c.tail) {
		c.truncated = true
	}
	for len(p) > 0 {
		k := copy(c.tail[c.tailPos:], p)
		p = p[k:]
		c.tailPos += k
		if c.tailPos == len(c.tail) {
			c.tailPos = 0
			c.tailFull = true
		}
	}
	return n, nil
}

func (c *capture) Bytes() []byte {
	if c.tail == nil {
		return c.head
	}
	out := append([]byte(nil), c.head...)
	if c.truncated {
		out = append(out, []byte("\n\n… [output truncated] …\n\n")...)
	}
	if c.tailFull {
		out = append(out, c.tail[c.tailPos:]...)
	}
	out = append(out, c.tail[:c.tailPos]...)
	return out
}

// decode converts process output to UTF-8. Output that is not valid UTF-8 is
// assumed to be in the console OEM code page (e.g. CP857 on Turkish Windows).
func decode(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	if s, ok := fromCodePage(b, 1 /* CP_OEMCP */); ok {
		return s
	}
	return string(b)
}

// DecodeText decodes file content: honours UTF-8/UTF-16 BOMs, accepts valid
// UTF-8, and otherwise falls back to the ANSI code page (e.g. Windows-1254).
func DecodeText(b []byte) string {
	switch {
	case len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF:
		return string(b[3:])
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		return utf16Decode(b[2:], false)
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		return utf16Decode(b[2:], true)
	case utf8.Valid(b):
		return string(b)
	}
	if s, ok := fromCodePage(b, 0 /* CP_ACP */); ok {
		return s
	}
	return string(b)
}

func utf16Decode(b []byte, bigEndian bool) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		if bigEndian {
			u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		} else {
			u[i] = uint16(b[2*i+1])<<8 | uint16(b[2*i])
		}
	}
	return windows.UTF16ToString(u)
}

var procMultiByteToWideChar = windows.NewLazySystemDLL("kernel32.dll").NewProc("MultiByteToWideChar")

func fromCodePage(b []byte, cp uint32) (string, bool) {
	if len(b) == 0 {
		return "", true
	}
	n, _, _ := procMultiByteToWideChar.Call(uintptr(cp), 0,
		uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0)
	if n == 0 {
		return "", false
	}
	buf := make([]uint16, n)
	n, _, _ = procMultiByteToWideChar.Call(uintptr(cp), 0,
		uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)),
		uintptr(unsafe.Pointer(&buf[0])), n)
	if n == 0 {
		return "", false
	}
	return windows.UTF16ToString(buf[:n]), true
}
