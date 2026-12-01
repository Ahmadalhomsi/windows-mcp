//go:build windows

package tools

import (
	"context"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/windows/registry"
)

var hives = map[string]registry.Key{
	"HKLM": registry.LOCAL_MACHINE, "HKEY_LOCAL_MACHINE": registry.LOCAL_MACHINE,
	"HKCU": registry.CURRENT_USER, "HKEY_CURRENT_USER": registry.CURRENT_USER,
	"HKCR": registry.CLASSES_ROOT, "HKEY_CLASSES_ROOT": registry.CLASSES_ROOT,
	"HKU": registry.USERS, "HKEY_USERS": registry.USERS,
	"HKCC": registry.CURRENT_CONFIG, "HKEY_CURRENT_CONFIG": registry.CURRENT_CONFIG,
}

func parseRegPath(p string) (registry.Key, string, error) {
	p = strings.Trim(strings.ReplaceAll(p, "/", `\`), `\ `)
	hive, rest, _ := strings.Cut(p, `\`)
	hive = strings.TrimSuffix(strings.ToUpper(hive), ":")
	k, ok := hives[hive]
	if !ok {
		return 0, "", fmt.Errorf("unknown registry hive %q (use HKLM, HKCU, HKCR, HKU or HKCC)", hive)
	}
	return k, rest, nil
}

type regValue struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Data any    `json:"data"`
}

func registerRegistry(s *mcp.Server, env *Env) {
	type regIn struct {
		Path  string `json:"path" jsonschema:"key path, e.g. HKLM\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion (32-bit apps: HKLM\\SOFTWARE\\WOW6432Node\\...)"`
		Value string `json:"value,omitempty" jsonschema:"read only this value name (omit to read all values; the default value is listed as (Default))"`
	}
	add(s, env, CatRead, &mcp.Tool{
		Name:        "registry_read",
		Description: "Read a registry key: its values (name, type, data) and subkey names. HKCU is the user the agent runs as. To change the registry use run_powershell.",
	}, func(ctx context.Context, in regIn) (*mcp.CallToolResult, error) {
		root, sub, err := parseRegPath(in.Path)
		if err != nil {
			return nil, err
		}
		k, err := registry.OpenKey(root, sub, registry.READ)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", in.Path, err)
		}
		defer k.Close()

		names := []string{in.Value}
		if in.Value == "" {
			names, _ = k.ReadValueNames(-1)
			sort.Strings(names)
		}
		vals := make([]regValue, 0, len(names))
		for _, n := range names {
			vals = append(vals, readValue(k, n))
		}
		var subkeys []string
		total := 0
		if in.Value == "" {
			subkeys, _ = k.ReadSubKeyNames(-1)
			sort.Strings(subkeys)
			total = len(subkeys)
			if len(subkeys) > 500 {
				subkeys = subkeys[:500]
			}
		}
		return jsonResult(map[string]any{"key": in.Path, "values": vals, "subkeys": subkeys, "subkey_count": total})
	})
}

func readValue(k registry.Key, name string) regValue {
	v := regValue{Name: name}
	if v.Name == "" {
		v.Name = "(Default)"
	}
	buf := make([]byte, 64<<10)
	n, typ, err := k.GetValue(name, buf)
	if err == registry.ErrShortBuffer || (err == nil && n > len(buf)) {
		buf = make([]byte, n)
		n, typ, err = k.GetValue(name, buf)
	}
	if err != nil {
		v.Type, v.Data = "error", err.Error()
		return v
	}
	switch typ {
	case registry.SZ, registry.EXPAND_SZ:
		v.Type = map[uint32]string{registry.SZ: "REG_SZ", registry.EXPAND_SZ: "REG_EXPAND_SZ"}[typ]
		v.Data, _, _ = k.GetStringValue(name)
	case registry.MULTI_SZ:
		v.Type = "REG_MULTI_SZ"
		v.Data, _, _ = k.GetStringsValue(name)
	case registry.DWORD, registry.QWORD:
		v.Type = map[uint32]string{registry.DWORD: "REG_DWORD", registry.QWORD: "REG_QWORD"}[typ]
		v.Data, _, _ = k.GetIntegerValue(name)
	default:
		v.Type = fmt.Sprintf("REG_BINARY(type %d)", typ)
		b := buf[:min(n, len(buf))]
		if len(b) > 512 {
			v.Data = hex.EncodeToString(b[:512]) + fmt.Sprintf("… (%d bytes)", n)
		} else {
			v.Data = hex.EncodeToString(b)
		}
	}
	return v
}
