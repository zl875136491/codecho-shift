package shift

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zl875136491/codecho-shift/store"
)

// PipelineParamSpec defines a required or optional pre-execution parameter.
type PipelineParamSpec struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Required    bool   `json:"required"`
	Default     string `json:"default,omitempty"`
	Description string `json:"description,omitempty"`
}

// PipelineStep defines one ordered step in a Shift pipeline DAG.
type PipelineStep struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Command          string `json:"command"`
	Cwd              string `json:"cwd,omitempty"`
	RequiresApproval bool   `json:"requires_approval,omitempty"`
}

// PipelineStepResult summarizes one executed step.
type PipelineStepResult struct {
	StepID   string `json:"step_id"`
	Title    string `json:"title"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
	Status   string `json:"status"` // COMPLETED | FAILED
}

// PipelineRunResult reports the outcome of RunPipeline.
type PipelineRunResult struct {
	PipelineName   string               `json:"pipeline_name"`
	EnvName        string               `json:"env_name"`
	Steps          []PipelineStepResult `json:"steps"`
	RolledBack     bool                 `json:"rolled_back,omitempty"`
	RollbackOutput string               `json:"rollback_output,omitempty"`
}

// ApprovalFunc blocks until a human or test harness approves/denies a guarded step.
type ApprovalFunc func(stepTitle, renderedCmd string) error

// RunPipeline validates pre-parameters, runs ordered pipeline steps with encrypted
// project credentials, triggers fail-closed approval gates when required by the
// pipeline, target server, or step, and invokes rollback_cmd on failure.
func RunPipeline(
	ctx context.Context,
	st *store.Store,
	projectID, tagFilter, pipelineName, defaultWorkDir string,
	params map[string]string,
	approve ApprovalFunc,
) (PipelineRunResult, error) {
	if st == nil {
		return PipelineRunResult{}, errors.New("shift pipeline: store is required")
	}
	proj, ok, err := st.GetShiftProject(ctx, projectID)
	if err != nil {
		return PipelineRunResult{}, err
	}
	if !ok {
		return PipelineRunResult{}, fmt.Errorf("shift pipeline: project %s not found", projectID)
	}
	pipe, ok, err := st.GetShiftPipeline(ctx, projectID, pipelineName)
	if err != nil {
		return PipelineRunResult{}, err
	}
	if !ok {
		return PipelineRunResult{}, fmt.Errorf("shift pipeline: %q not found in project %s", pipelineName, proj.Name)
	}
	effectiveTag := strings.TrimSpace(tagFilter)
	if effectiveTag == "" {
		effectiveTag = strings.TrimSpace(pipe.Tag)
	}
	if strings.TrimSpace(defaultWorkDir) == "" && strings.TrimSpace(pipe.RepoID) != "" {
		if repo, hasRepo, rErr := st.GetProjectRepo(ctx, pipe.RepoID); rErr == nil && hasRepo {
			defaultWorkDir = repo.Path
		}
	}

	resolvedParams, err := resolveAndValidateParams(pipe.PreParamsSchema, params)
	if err != nil {
		return PipelineRunResult{}, err
	}

	var steps []PipelineStep
	if err := json.Unmarshal([]byte(pipe.OrderedSteps), &steps); err != nil {
		return PipelineRunResult{}, fmt.Errorf("shift pipeline: invalid ordered_steps json: %w", err)
	}
	if len(steps) == 0 {
		return PipelineRunResult{}, errors.New("shift pipeline: ordered_steps is empty")
	}

	result := PipelineRunResult{
		PipelineName: pipe.Name,
		EnvName:      effectiveTag,
	}

	serverNeedsApproval := false
	if strings.TrimSpace(pipe.ServerName) != "" {
		if srv, hasSrv, _ := st.GetShiftServerByName(ctx, projectID, pipe.ServerName); hasSrv && srv.RequiresApproval {
			serverNeedsApproval = true
		}
	}
	pipeNeedsApproval := pipe.RequiresApproval || serverNeedsApproval
	approvedBatch := false

	for i, step := range steps {
		renderedCmd := substituteParams(step.Command, resolvedParams)
		cwd := substituteParams(step.Cwd, resolvedParams)
		if strings.TrimSpace(cwd) == "" {
			cwd = defaultWorkDir
		}
		if step.RequiresApproval || (pipeNeedsApproval && !approvedBatch) {
			if approve == nil {
				return result, fmt.Errorf("shift pipeline: approval handler required before executing step %d (%s)", i+1, step.Title)
			}
			if err := approve(step.Title, renderedCmd); err != nil {
				return result, fmt.Errorf("shift pipeline: approval denied at step %q: %w", step.Title, err)
			}
			if pipeNeedsApproval && !step.RequiresApproval {
				approvedBatch = true
			}
		}

		cmdRes, runErr := RunCommandWithEnv(ctx, st, projectID, effectiveTag, renderedCmd, cwd)
		sr := PipelineStepResult{
			StepID:   step.ID,
			Title:    step.Title,
			ExitCode: cmdRes.ExitCode,
			Output:   cmdRes.Output,
			Status:   "COMPLETED",
		}
		if runErr != nil {
			sr.Status = "FAILED"
			result.Steps = append(result.Steps, sr)
			if strings.TrimSpace(pipe.RollbackCmd) != "" {
				rbCmd := substituteParams(pipe.RollbackCmd, resolvedParams)
				rbRes, _ := RunCommandWithEnv(ctx, st, projectID, effectiveTag, rbCmd, cwd)
				result.RolledBack = true
				result.RollbackOutput = rbRes.Output
			}
			return result, fmt.Errorf("shift pipeline step %q failed: %w", step.Title, runErr)
		}
		result.Steps = append(result.Steps, sr)
	}

	return result, nil
}

func resolveAndValidateParams(schemaJSON string, provided map[string]string) (map[string]string, error) {
	resolved := make(map[string]string, len(provided))
	for k, v := range provided {
		if err := validateSafeParamValue(k, v); err != nil {
			return nil, err
		}
		resolved[k] = v
	}

	if strings.TrimSpace(schemaJSON) == "" || strings.TrimSpace(schemaJSON) == "[]" {
		return resolved, nil
	}
	var specs []PipelineParamSpec
	if err := json.Unmarshal([]byte(schemaJSON), &specs); err != nil {
		return nil, fmt.Errorf("shift pipeline: invalid pre_params_schema: %w", err)
	}
	var missing []string
	for _, spec := range specs {
		val := strings.TrimSpace(resolved[spec.Name])
		if val == "" {
			val = strings.TrimSpace(spec.Default)
		}
		if val == "" {
			if spec.Required {
				missing = append(missing, spec.Name)
			}
			continue
		}
		if err := validateSafeParamValue(spec.Name, val); err != nil {
			return nil, err
		}
		resolved[spec.Name] = val
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("shift pipeline: missing required pre-params: %s", strings.Join(missing, ", "))
	}
	return resolved, nil
}

func validateSafeParamValue(name, value string) error {
	if strings.ContainsAny(value, "\n\r\x00") {
		return fmt.Errorf("shift pipeline: param %q contains invalid control characters", name)
	}
	return nil
}

func substituteParams(tmpl string, params map[string]string) string {
	out := tmpl
	for k, v := range params {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}
	return out
}
