package shift

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/zl875136491/codecho-shift/store"
)

// RuleViolationError indicates that a command or working directory matched an
// active STRICT_BLOCK Shift rule and was physically blocked before execution.
type RuleViolationError struct {
	Rule store.ShiftRule
}

func (e *RuleViolationError) Error() string {
	return fmt.Sprintf("shift STRICT_BLOCK rule triggered (%s): %s", e.Rule.Category, e.Rule.RuleText)
}

type secretVariant struct {
	keyName string
	needle  string
}

// Redactor scrubs plaintext secrets (raw, base64, and URL-encoded forms) from
// subprocess logs and outputs before any text is returned to an Agent or UI.
type Redactor struct {
	variants []secretVariant
}

// NewRedactor builds a deterministic Redactor sorted longest-secret-first so
// composite secrets are replaced cleanly before shorter substrings.
func NewRedactor(secrets map[string]string) *Redactor {
	var variants []secretVariant
	seen := make(map[string]bool)
	add := func(keyName, needle string) {
		if len(needle) < 4 || seen[needle] {
			return
		}
		seen[needle] = true
		variants = append(variants, secretVariant{keyName: keyName, needle: needle})
	}
	for k, v := range secrets {
		if v == "" {
			continue
		}
		add(k, v)
		add(k, base64.StdEncoding.EncodeToString([]byte(v)))
		add(k, base64.RawURLEncoding.EncodeToString([]byte(v)))
		add(k, url.QueryEscape(v))
	}
	sort.Slice(variants, func(i, j int) bool {
		if len(variants[i].needle) != len(variants[j].needle) {
			return len(variants[i].needle) > len(variants[j].needle)
		}
		return variants[i].keyName < variants[j].keyName
	})
	return &Redactor{variants: variants}
}

// Redact replaces all tracked secret variants with `***[REDACTED:KEY_NAME]***`.
func (r *Redactor) Redact(input string) string {
	if r == nil || len(r.variants) == 0 || input == "" {
		return input
	}
	out := input
	for _, v := range r.variants {
		if strings.Contains(out, v.needle) {
			out = strings.ReplaceAll(out, v.needle, "***[REDACTED:"+v.keyName+"]***")
		}
	}
	return out
}

// CheckCommandRules evaluates STRICT_BLOCK rules with TriggerPattern against
// command and cwd.
func CheckCommandRules(rules []store.ShiftRule, command, cwd string) error {
	for _, rule := range rules {
		if !rule.IsActive || strings.ToUpper(strings.TrimSpace(rule.Enforcement)) != "STRICT_BLOCK" {
			continue
		}
		pat := strings.TrimSpace(rule.TriggerPattern)
		if pat == "" {
			continue
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			if strings.Contains(command, pat) || (cwd != "" && strings.Contains(cwd, pat)) {
				return &RuleViolationError{Rule: rule}
			}
			continue
		}
		if re.MatchString(command) || (cwd != "" && re.MatchString(cwd)) {
			return &RuleViolationError{Rule: rule}
		}
	}
	return nil
}

// CommandResult captures redacted output and exit status from RunCommandWithEnv.
type CommandResult struct {
	EnvName  string `json:"env_name"`
	Command  string `json:"command"`
	Cwd      string `json:"cwd"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
}

// RunCommandWithEnv validates STRICT_BLOCK rules, decrypts the project's
// Shift credentials in-memory (optionally filtered by tag), injects them into
// cmd.Env, executes command, and returns redacted stdout+stderr.
func RunCommandWithEnv(ctx context.Context, st *store.Store, projectID, tagFilter, command, cwd string) (CommandResult, error) {
	if st == nil {
		return CommandResult{}, errors.New("shift: store is required")
	}
	if strings.TrimSpace(command) == "" {
		return CommandResult{}, errors.New("shift: command is required")
	}
	proj, ok, err := st.GetShiftProject(ctx, projectID)
	if err != nil {
		return CommandResult{}, err
	}
	if !ok {
		return CommandResult{}, fmt.Errorf("shift: project %s not found", projectID)
	}
	tagFilter = strings.TrimSpace(tagFilter)

	rules, err := st.ListShiftRules(ctx, projectID, tagFilter, true)
	if err != nil {
		return CommandResult{}, err
	}
	secrets, err := st.DecryptShiftCredentialsByTag(ctx, projectID, tagFilter)
	if err != nil {
		return CommandResult{}, err
	}

	if err := CheckCommandRules(rules, command, cwd); err != nil {
		return CommandResult{EnvName: tagFilter, Command: command, Cwd: cwd, ExitCode: 126}, err
	}

	if strings.TrimSpace(cwd) == "" {
		if repos, rErr := st.ListProjectRepos(ctx, projectID); rErr == nil && len(repos) > 0 {
			cwd = repos[0].Path
		} else if bindings, bErr := st.ListShiftBindingsByProject(ctx, projectID); bErr == nil && len(bindings) > 0 {
			cwd = bindings[0].WorkDir
		}
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	if strings.TrimSpace(cwd) != "" {
		cmd.Dir = cwd
	}

	extraEnv := map[string]string{
		"CODAWAY_PROJECT_SHIFT_ID": proj.ProjectShiftID,
		"CODAWAY_PROJECT_NAME":     proj.Name,
	}
	if tagFilter != "" {
		extraEnv["CODAWAY_SHIFT_TAG"] = tagFilter
	}
	envList := mergeEnvVars(os.Environ(), nil, secrets, extraEnv)
	cmd.Env = envList

	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	runErr := cmd.Run()

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	redactor := NewRedactor(secrets)
	redactedOut := redactor.Redact(combined.String())
	if runErr != nil {
		return CommandResult{
			EnvName:  tagFilter,
			Command:  command,
			Cwd:      cwd,
			ExitCode: exitCode,
			Output:   redactedOut,
		}, fmt.Errorf("command exited with code %d: %w", exitCode, errors.New(redactor.Redact(runErr.Error())))
	}
	return CommandResult{
		EnvName:  tagFilter,
		Command:  command,
		Cwd:      cwd,
		ExitCode: 0,
		Output:   redactedOut,
	}, nil
}

func mergeEnvVars(base []string, layers ...map[string]string) []string {
	envMap := make(map[string]string, len(base)+16)
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			envMap[k] = v
		}
	}
	for _, layer := range layers {
		for k, v := range layer {
			k = strings.TrimSpace(k)
			if k != "" {
				envMap[k] = v
			}
		}
	}
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}
