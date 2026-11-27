package shift

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zl875136491/codecho-shift/gitstate"
)

const (
	AnchorDirName  = ".codaway"
	AnchorFileName = "shift_info.yaml"
)

// Anchor is the repository-local YAML pointer in `<work_dir>/.codaway/shift_info.yaml`.
type Anchor struct {
	Version        int
	ProjectShiftID string
	ProjectName    string
	BoundAt        string
}

// AnchorPath returns `<workDir>/.codaway/shift_info.yaml`.
func AnchorPath(workDir string) string {
	return filepath.Join(workDir, AnchorDirName, AnchorFileName)
}

// ReadAnchor reads and parses `<workDir>/.codaway/shift_info.yaml`.
func ReadAnchor(workDir string) (Anchor, bool, error) {
	if strings.TrimSpace(workDir) == "" {
		return Anchor{}, false, nil
	}
	raw, err := os.ReadFile(AnchorPath(workDir))
	if errors.Is(err, os.ErrNotExist) {
		return Anchor{}, false, nil
	}
	if err != nil {
		return Anchor{}, false, err
	}
	a := parseAnchorYAML(string(raw))
	if strings.TrimSpace(a.ProjectShiftID) == "" {
		return Anchor{}, false, errors.New("shift: anchor missing project_shift_id")
	}
	return a, true, nil
}

// WriteAnchor persists `<workDir>/.codaway/shift_info.yaml` atomically and
// guarantees `.codaway/` and `.codecho/` are listed in `.git/info/exclude`.
func WriteAnchor(workDir string, a Anchor) error {
	if strings.TrimSpace(workDir) == "" || strings.TrimSpace(a.ProjectShiftID) == "" {
		return errors.New("shift: workDir and project_shift_id are required to write anchor")
	}
	if a.Version <= 0 {
		a.Version = 2
	}
	if strings.TrimSpace(a.BoundAt) == "" {
		a.BoundAt = time.Now().UTC().Format(time.RFC3339)
	}

	dir := filepath.Join(workDir, AnchorDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("shift: create %s: %w", dir, err)
	}

	content := formatAnchorYAML(a)
	target := AnchorPath(workDir)
	tmp, err := os.CreateTemp(dir, "shift_info.*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		os.Remove(tmpName)
		return err
	}

	return gitstate.EnsureGitInfoExclude(workDir, ".codaway/", ".codecho/")
}

// RemoveAnchor removes `<workDir>/.codaway/shift_info.yaml` if present.
func RemoveAnchor(workDir string) error {
	target := AnchorPath(workDir)
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Clean up `.codaway` directory only when empty.
	_ = os.Remove(filepath.Join(workDir, AnchorDirName))
	return nil
}

func formatAnchorYAML(a Anchor) string {
	return fmt.Sprintf(
		"# Codaway Shift Project Anchor (Do not commit to Git)\n"+
			"version: %d\n"+
			"project_shift_id: %q\n"+
			"project_name: %q\n"+
			"bound_at: %q\n",
		a.Version, a.ProjectShiftID, a.ProjectName, a.BoundAt,
	)
}

func parseAnchorYAML(src string) Anchor {
	var a Anchor
	for _, rawLine := range strings.Split(src, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := cleanYAMLValue(v)
		switch key {
		case "version":
			if n, err := strconv.Atoi(val); err == nil {
				a.Version = n
			}
		case "project_shift_id":
			a.ProjectShiftID = val
		case "project_name":
			a.ProjectName = val
		case "bound_at":
			a.BoundAt = val
		}
	}
	return a
}

func cleanYAMLValue(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if (strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`)) ||
		(strings.HasPrefix(s, `'`) && strings.HasSuffix(s, `'`)) {
		if len(s) >= 2 {
			if s[0] == '"' {
				if u, err := strconv.Unquote(s); err == nil {
					return u
				}
			}
			return s[1 : len(s)-1]
		}
	}
	if idx := strings.Index(s, " #"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}
