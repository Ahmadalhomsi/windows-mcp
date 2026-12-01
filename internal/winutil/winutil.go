//go:build windows

// Package winutil contains small Win32 helpers used by the agent.
package winutil

import (
	"errors"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

var (
	user32                            = windows.NewLazySystemDLL("user32.dll")
	kernel32                          = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	procAttachConsole                 = kernel32.NewProc("AttachConsole")
)

// IsElevated reports whether the process runs with an elevated (admin) token.
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// SetDPIAware makes the process per-monitor DPI aware so screenshots are full resolution.
func SetDPIAware() {
	const perMonitorV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	if procSetProcessDpiAwarenessContext.Find() == nil {
		if r, _, _ := procSetProcessDpiAwarenessContext.Call(perMonitorV2); r != 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
}

// AttachParentConsole lets a GUI-subsystem binary print to the console it was
// launched from (used for --version and other CLI flags).
func AttachParentConsole() {
	// If output is redirected (pipe/file), the inherited handles already work.
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		if t, _ := windows.GetFileType(h); t == windows.FILE_TYPE_PIPE || t == windows.FILE_TYPE_DISK {
			return
		}
	}
	const attachParentProcess = ^uintptr(0)
	if r, _, _ := procAttachConsole.Call(attachParentProcess); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
	}
}

// ErrAlreadyRunning is returned when another instance holds the lock.
var ErrAlreadyRunning = errors.New("another instance is already running")

// SingleInstance acquires a per-session named mutex. If wait > 0 it retries
// until the other instance exits (used when restarting as administrator).
func SingleInstance(name string, wait time.Duration) (release func(), err error) {
	n, _ := windows.UTF16PtrFromString(`Local\` + name)
	deadline := time.Now().Add(wait)
	for {
		h, err := windows.CreateMutex(nil, true, n)
		if err == nil {
			return func() { windows.ReleaseMutex(h); windows.CloseHandle(h) }, nil
		}
		if h != 0 {
			windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, ErrAlreadyRunning
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// RunElevated starts exe with args through the UAC "runas" verb.
func RunElevated(exe string, args []string) error {
	return shellExecute("runas", exe, quoteArgs(args))
}

// Open opens a file or folder with its default handler.
func Open(path string) error { return shellExecute("open", path, "") }

// OpenWith opens path with a specific program (e.g. notepad.exe).
func OpenWith(program, path string) error {
	return shellExecute("open", program, quoteArgs([]string{path}))
}

func shellExecute(verb, file, args string) error {
	v, _ := windows.UTF16PtrFromString(verb)
	f, _ := windows.UTF16PtrFromString(file)
	var a *uint16
	if args != "" {
		a, _ = windows.UTF16PtrFromString(args)
	}
	return windows.ShellExecute(0, v, f, a, nil, windows.SW_SHOWNORMAL)
}

func quoteArgs(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = windows.EscapeArg(a)
	}
	return strings.Join(q, " ")
}

// Message box flags.
const (
	MBInfo   = windows.MB_ICONINFORMATION
	MBWarn   = windows.MB_ICONWARNING
	MBError  = windows.MB_ICONERROR
	MBYesNo  = windows.MB_YESNO
	IDYes    = 6
	mbCommon = windows.MB_TOPMOST | windows.MB_SETFOREGROUND
)

// MessageBox shows a modal message box and returns the button id.
func MessageBox(title, text string, flags uint32) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(title)
	r, _ := windows.MessageBox(0, t, c, flags|mbCommon)
	return int(r)
}
