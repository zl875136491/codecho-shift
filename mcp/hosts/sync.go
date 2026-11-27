package hosts

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
)

const (
	// ShiftMCPServerName is the registered MCP server identifier in external AI GUIs and CLIs.
	ShiftMCPServerName = "codecho-shift"

	codexMarkerStart = "# >>> codecho-shift mcp >>>"
	codexMarkerEnd   = "# <<< codecho-shift mcp <<<"
)

// HostSyncResult describes the outcome of syncing `codecho shift mcp` into one GUI/CLI config.
type HostSyncResult struct {
	Driver string `json:"driver"`
	Target string `json:"target"`
	Path   string `json:"path"`
	Action string `json:"action"` // "installed" | "removed" | "skipped" | "error"
	Detail string `json:"detail,omitempty"`
}

// ResolveHostGUIHome resolves the home directory where host GUI/CLI configs live.
// During `go test`, it never touches the real $HOME unless CODAWAY_GUI_HOME is set
// (defaulting to <CODAWAY_STATE_DIR>/gui_home when CODAWAY_STATE_DIR is set, or false otherwise).
func ResolveHostGUIHome() (string, bool) {
	if h := strings.TrimSpace(os.Getenv("CODAWAY_GUI_HOME")); h != "" {
		return h, true
	}
	if IsTestProcess() {
		if sd := strings.TrimSpace(os.Getenv("CODAWAY_STATE_DIR")); sd != "" {
			return filepath.Join(sd, "gui_home"), true
		}
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", false
	}
	return home, true
}

// ResolveCodechoBinaryPath resolves the codecho executable path written into host GUI MCP configs.
func ResolveCodechoBinaryPath() string {
	if override := strings.TrimSpace(os.Getenv("CODECHO_BIN_PATH")); override != "" {
		return override
	}
	if exe, err := os.Executable(); err == nil && exe != "" && !looksLikeTestExecutable(exe) {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
			return resolved
		}
		return exe
	}
	if found, err := exec.LookPath("codecho"); err == nil && found != "" {
		return found
	}
	return "codecho"
}

// Sync registers Shift MCP for the enabled host driver IDs.
func Sync(enabled map[string]bool) ([]HostSyncResult, error) {
	home, ok := ResolveHostGUIHome()
	if !ok {
		return nil, nil
	}
	bin := ResolveCodechoBinaryPath()

	type jsonTarget struct {
		driver          string
		target          string
		path            string
		rootKey         string
		onlyIfDirExists bool
		entry           map[string]any
	}

	targets := []jsonTarget{
		{
			driver:  "CURSOR",
			target:  "Cursor",
			path:    filepath.Join(home, ".cursor", "mcp.json"),
			rootKey: "mcpServers",
			entry: map[string]any{
				"command": bin,
				"args":    []any{"shift", "mcp"},
			},
		},
		{
			driver:  "ANTIGRAVITY",
			target:  "Antigravity",
			path:    filepath.Join(home, ".gemini", "config", "mcp_config.json"),
			rootKey: "mcpServers",
			entry: map[string]any{
				"command": bin,
				"args":    []any{"shift", "mcp"},
			},
		},
		{
			driver:  "CLAUDE_CODE",
			target:  "Claude Code",
			path:    filepath.Join(home, ".claude.json"),
			rootKey: "mcpServers",
			entry: map[string]any{
				"type":    "stdio",
				"command": bin,
				"args":    []any{"shift", "mcp"},
			},
		},
		{
			driver:  "OPENCODE",
			target:  "OpenCode",
			path:    filepath.Join(home, ".config", "opencode", "opencode.json"),
			rootKey: "mcp",
			entry: map[string]any{
				"type":    "local",
				"command": []any{bin, "shift", "mcp"},
				"enabled": true,
			},
		},
	}

	// Register Claude Desktop GUI config when its app config directory exists.
	for _, claudeDir := range claudeDesktopDirs(home) {
		targets = append(targets, jsonTarget{
			driver:          "CLAUDE_CODE",
			target:          "Claude Desktop",
			path:            filepath.Join(claudeDir, "claude_desktop_config.json"),
			rootKey:         "mcpServers",
			onlyIfDirExists: true,
			entry: map[string]any{
				"command": bin,
				"args":    []any{"shift", "mcp"},
			},
		})
	}

	var results []HostSyncResult
	var errs []error

	for _, t := range targets {
		wantEnabled := enabled[t.driver]
		if t.onlyIfDirExists {
			if st, statErr := os.Stat(filepath.Dir(t.path)); statErr != nil || !st.IsDir() {
				continue
			}
		}
		action, err := syncJSONMCPServerFile(t.path, t.rootKey, ShiftMCPServerName, t.entry, wantEnabled)
		res := HostSyncResult{
			Driver: t.driver,
			Target: t.target,
			Path:   t.path,
			Action: action,
		}
		if err != nil {
			res.Action = "error"
			res.Detail = err.Error()
			errs = append(errs, fmt.Errorf("%s (%s): %w", t.target, t.path, err))
		}
		results = append(results, res)
	}

	// Sync Codex TOML config.
	codexPath := filepath.Join(home, ".codex", "config.toml")
	codexAction, err := syncCodexTOMLMCP(codexPath, bin, enabled["CODEX"])
	codexRes := HostSyncResult{
		Driver: "CODEX",
		Target: "Codex",
		Path:   codexPath,
		Action: codexAction,
	}
	if err != nil {
		codexRes.Action = "error"
		codexRes.Detail = err.Error()
		errs = append(errs, fmt.Errorf("Codex (%s): %w", codexPath, err))
	}
	results = append(results, codexRes)

	return results, errors.Join(errs...)
}

func claudeDesktopDirs(home string) []string {
	if runtime.GOOS == "darwin" {
		return []string{filepath.Join(home, "Library", "Application Support", "Claude")}
	}
	return []string{filepath.Join(home, ".config", "Claude")}
}

func syncJSONMCPServerFile(path, rootKey, serverName string, entry map[string]any, enabled bool) (string, error) {
	raw, readErr := os.ReadFile(path)
	fileExists := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return "error", readErr
	}

	if !enabled {
		if !fileExists {
			return "skipped", nil
		}
		root, err := decodeJSONObject(raw)
		if err != nil {
			return "error", err
		}
		servers, ok := root[rootKey].(map[string]any)
		if !ok {
			return "skipped", nil
		}
		if _, present := servers[serverName]; !present {
			return "skipped", nil
		}
		delete(servers, serverName)
		if err := writeJSONObjectPreservingMode(path, root); err != nil {
			return "error", err
		}
		return "removed", nil
	}

	var root map[string]any
	if fileExists && len(strings.TrimSpace(string(raw))) > 0 {
		var err error
		root, err = decodeJSONObject(raw)
		if err != nil {
			return "error", err
		}
	} else {
		root = map[string]any{}
	}

	var servers map[string]any
	if existing, ok := root[rootKey]; ok && existing != nil {
		casted, ok := existing.(map[string]any)
		if !ok {
			return "error", fmt.Errorf("%q is not a JSON object", rootKey)
		}
		servers = casted
	} else {
		servers = map[string]any{}
	}

	if cur, exists := servers[serverName].(map[string]any); exists && reflect.DeepEqual(cur, entry) {
		return "installed", nil
	}
	servers[serverName] = entry
	root[rootKey] = servers

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "error", err
	}
	if err := writeJSONObjectPreservingMode(path, root); err != nil {
		return "error", err
	}
	return "installed", nil
}

func decodeJSONObject(raw []byte) (map[string]any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return map[string]any{}, nil
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		return nil, err
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, nil
}

func writeJSONObjectPreservingMode(path string, root map[string]any) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return writeFileAtomic(path, out, mode)
}

func syncCodexTOMLMCP(path, bin string, enabled bool) (string, error) {
	raw, readErr := os.ReadFile(path)
	fileExists := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return "error", readErr
	}

	existing := string(raw)
	stripped, hadEntry := stripCodexShiftBlock(existing)

	if !enabled {
		if !fileExists || !hadEntry {
			return "skipped", nil
		}
		mode := os.FileMode(0o600)
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
		return "removed", writeFileAtomic(path, []byte(stripped), mode)
	}

	block := strings.Join([]string{
		codexMarkerStart,
		fmt.Sprintf("[mcp_servers.%s]", ShiftMCPServerName),
		fmt.Sprintf("command = %s", strconv.Quote(bin)),
		`args = ["shift", "mcp"]`,
		codexMarkerEnd,
	}, "\n")

	var next strings.Builder
	trimmedStripped := strings.TrimRight(stripped, "\r\n")
	if trimmedStripped != "" {
		next.WriteString(trimmedStripped)
		next.WriteString("\n\n")
	}
	next.WriteString(block)
	next.WriteByte('\n')

	if fileExists && existing == next.String() {
		return "installed", nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "error", err
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	if err := writeFileAtomic(path, []byte(next.String()), mode); err != nil {
		return "error", err
	}
	return "installed", nil
}

func stripCodexShiftBlock(src string) (string, bool) {
	if strings.TrimSpace(src) == "" {
		return "", false
	}
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []string
	inMarkerBlock := false
	inBareSection := false
	changed := false

	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == codexMarkerStart {
			inMarkerBlock = true
			changed = true
			continue
		}
		if inMarkerBlock {
			if trim == codexMarkerEnd {
				inMarkerBlock = false
			}
			continue
		}
		if trim == "[mcp_servers."+ShiftMCPServerName+"]" || trim == `[mcp_servers."`+ShiftMCPServerName+`"]` {
			inBareSection = true
			changed = true
			continue
		}
		if inBareSection {
			if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
				inBareSection = false
			} else {
				continue
			}
		}
		out = append(out, line)
	}
	result := strings.TrimSpace(strings.Join(out, "\n"))
	if result != "" {
		result += "\n"
	}
	return result, changed
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".codecho-sync-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

// IsTestProcess reports whether the current process is a Go test binary.
func IsTestProcess() bool {
	if flag.Lookup("test.v") != nil {
		return true
	}
	exe, err := os.Executable()
	if err == nil && looksLikeTestExecutable(exe) {
		return true
	}
	if len(os.Args) > 0 && looksLikeTestExecutable(os.Args[0]) {
		return true
	}
	return false
}

func looksLikeTestExecutable(p string) bool {
	slash := filepath.ToSlash(p)
	return strings.HasSuffix(slash, ".test") || strings.HasSuffix(slash, ".test.exe") || strings.Contains(slash, "/_test/")
}
