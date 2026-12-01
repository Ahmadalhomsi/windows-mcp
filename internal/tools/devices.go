//go:build windows

package tools

import (
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Device Manager problem codes (CM_PROB_*).
var problemText = map[uint32]string{
	1: "Not configured correctly", 3: "Driver may be corrupted / low memory", 10: "Device cannot start",
	12: "Not enough free resources", 14: "Restart required", 18: "Reinstall drivers", 19: "Registry configuration problem",
	21: "Being removed", 22: "Disabled", 24: "Not present or not working", 28: "Drivers not installed",
	29: "Disabled by firmware", 31: "Not working properly (driver load failed)", 32: "Driver service disabled",
	37: "Driver failed to initialise", 39: "Driver corrupted or missing", 43: "Stopped: device reported problems",
	45: "Not currently connected", 48: "Driver blocked", 52: "Driver signature cannot be verified",
}

type device struct {
	Name         string `json:"name"`
	Class        string `json:"class,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
	InstanceID   string `json:"device_id"`
	Problem      uint32 `json:"error_code,omitempty"`
	ProblemText  string `json:"error_text,omitempty"`
}

// enumDevices lists present devices via SetupAPI (much faster than WMI's Win32_PnPEntity).
func enumDevices() ([]device, error) {
	set, err := windows.SetupDiGetClassDevsEx(nil, "", 0, windows.DIGCF_PRESENT|windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return nil, err
	}
	defer set.Close()
	classCache := map[windows.GUID]string{}
	var out []device
	for i := 0; ; i++ {
		d, err := set.EnumDeviceInfo(i)
		if err != nil {
			if err == windows.ERROR_NO_MORE_ITEMS {
				break
			}
			continue
		}
		var dev device
		dev.InstanceID, _ = set.DeviceInstanceID(d)
		dev.Name, dev.Class, dev.Manufacturer = enumProps(dev.InstanceID)
		if dev.Class == "" {
			dev.Class = className(&d.ClassGUID, classCache)
		}
		var status, problem uint32
		if windows.CM_Get_DevNode_Status(&status, &problem, d.DevInst, 0) == nil && status&0x400 != 0 { // DN_HAS_PROBLEM
			dev.Problem = problem
			dev.ProblemText = problemText[problem]
		}
		out = append(out, dev)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Class != out[j].Class {
			return out[i].Class < out[j].Class
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func deviceReport(includeUSB bool, class string) any {
	devs, err := enumDevices()
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	problems, ports, display := []device{}, []device{}, []device{}
	var usb, byClass []device
	monitors := 0
	for _, d := range devs {
		if d.Problem != 0 && d.Problem != 45 {
			problems = append(problems, d)
		}
		switch strings.ToLower(d.Class) {
		case "ports":
			ports = append(ports, d)
		case "display":
			display = append(display, d)
		case "monitor":
			monitors++
		}
		id := strings.ToUpper(d.InstanceID)
		if includeUSB && (strings.HasPrefix(id, `USB\`) || strings.HasPrefix(id, `HID\`)) {
			usb = append(usb, d)
		}
		if class != "" {
			if ok, _ := filepath.Match(strings.ToLower(class), strings.ToLower(d.Class)); ok {
				byClass = append(byClass, d)
			}
		}
	}
	r := map[string]any{
		"total_present_devices": len(devs),
		"problem_devices":       problems,
		"com_ports":             ports,
		"serialcomm_map":        serialComm(),
		"display_adapters":      display,
		"monitors":              monitors,
	}
	if includeUSB {
		r["usb_hid_devices"] = usb
	}
	if class != "" {
		r["class_devices"] = byClass
	}
	return r
}

// serialComm returns the kernel's device -> COMx map (includes USB virtual COM ports).
func serialComm() map[string]string {
	out := map[string]string{}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DEVICEMAP\SERIALCOMM`, registry.QUERY_VALUE)
	if err != nil {
		return out
	}
	defer k.Close()
	names, _ := k.ReadValueNames(-1)
	for _, n := range names {
		if v, _, err := k.GetStringValue(n); err == nil {
			out[n] = v
		}
	}
	return out
}

// enumProps reads device properties straight from the Enum registry key;
// SetupDiGetDeviceRegistryProperty can be very slow on some machines.
func enumProps(instanceID string) (name, class, mfg string) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Enum\`+instanceID, registry.QUERY_VALUE)
	if err != nil {
		return instanceID, "", ""
	}
	defer k.Close()
	get := func(v string) string {
		s, _, _ := k.GetStringValue(v)
		// Localised values look like "@oem12.inf,%desc%;Actual Name".
		if i := strings.LastIndex(s, ";"); strings.HasPrefix(s, "@") && i >= 0 {
			s = s[i+1:]
		}
		return s
	}
	name = get("FriendlyName")
	if name == "" {
		name = get("DeviceDesc")
	}
	if name == "" {
		name = instanceID
	}
	return name, get("Class"), get("Mfg")
}

func className(g *windows.GUID, cache map[windows.GUID]string) string {
	if n, ok := cache[*g]; ok {
		return n
	}
	n, _ := windows.SetupDiClassNameFromGuidEx(g, "")
	cache[*g] = n
	return n
}
