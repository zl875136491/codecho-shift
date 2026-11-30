package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

const schemaV11 = `
CREATE TABLE IF NOT EXISTS shift_projects (
    project_shift_id TEXT PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    description      TEXT NOT NULL DEFAULT '',
    git_remote_url   TEXT NOT NULL DEFAULT '',
    default_env      TEXT NOT NULL DEFAULT 'dev',
    profile_json     TEXT NOT NULL DEFAULT '{}',
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS shift_bindings (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    work_dir         TEXT NOT NULL UNIQUE,
    last_used_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_shift_bindings_project ON shift_bindings(project_shift_id);

CREATE TABLE IF NOT EXISTS shift_environments (
    id                TEXT PRIMARY KEY,
    project_shift_id  TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    name              TEXT NOT NULL,
    risk_level        TEXT NOT NULL DEFAULT 'SAFE',
    requires_approval INTEGER NOT NULL DEFAULT 1,
    env_vars_template TEXT NOT NULL DEFAULT '{}',
    UNIQUE(project_shift_id, name)
);
CREATE INDEX IF NOT EXISTS idx_shift_envs_project ON shift_environments(project_shift_id);

CREATE TABLE IF NOT EXISTS shift_servers (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    env_id           TEXT NOT NULL REFERENCES shift_environments(id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    host             TEXT NOT NULL,
    port             INTEGER NOT NULL DEFAULT 22,
    ssh_user         TEXT NOT NULL DEFAULT '',
    ssh_alias        TEXT NOT NULL DEFAULT '',
    role             TEXT NOT NULL DEFAULT 'app',
    deploy_path      TEXT NOT NULL DEFAULT '',
    service_name     TEXT NOT NULL DEFAULT '',
    notes            TEXT NOT NULL DEFAULT '',
    UNIQUE(project_shift_id, env_id, name)
);
CREATE INDEX IF NOT EXISTS idx_shift_servers_project ON shift_servers(project_shift_id, env_id);

CREATE TABLE IF NOT EXISTS shift_credentials (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    env_id           TEXT NOT NULL REFERENCES shift_environments(id) ON DELETE CASCADE,
    key_name         TEXT NOT NULL,
    provider         TEXT NOT NULL DEFAULT '',
    encrypted_value  BLOB NOT NULL,
    expose_policy    TEXT NOT NULL DEFAULT 'INJECT_ONLY',
    updated_at       INTEGER NOT NULL,
    UNIQUE(project_shift_id, env_id, key_name)
);
CREATE INDEX IF NOT EXISTS idx_shift_creds_project ON shift_credentials(project_shift_id, env_id);

CREATE TABLE IF NOT EXISTS shift_rules (
    id                  TEXT PRIMARY KEY,
    project_shift_id    TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    env_id              TEXT REFERENCES shift_environments(id) ON DELETE CASCADE,
    category            TEXT NOT NULL DEFAULT 'WORKFLOW',
    enforcement         TEXT NOT NULL DEFAULT 'ADVISORY',
    trigger_pattern     TEXT NOT NULL DEFAULT '',
    rule_text           TEXT NOT NULL,
    is_active           INTEGER NOT NULL DEFAULT 1,
    created_from_prompt TEXT NOT NULL DEFAULT '',
    created_at          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_shift_rules_project ON shift_rules(project_shift_id, is_active);

CREATE TABLE IF NOT EXISTS shift_decisions (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    topic            TEXT NOT NULL,
    choice           TEXT NOT NULL,
    rationale        TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'active',
    superseded_by    TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_shift_decisions_project ON shift_decisions(project_shift_id, status);

CREATE TABLE IF NOT EXISTS shift_pipelines (
    id                TEXT PRIMARY KEY,
    project_shift_id  TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    env_id            TEXT NOT NULL REFERENCES shift_environments(id) ON DELETE CASCADE,
    name              TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    pre_params_schema TEXT NOT NULL DEFAULT '[]',
    ordered_steps     TEXT NOT NULL DEFAULT '[]',
    rollback_cmd      TEXT NOT NULL DEFAULT '',
    UNIQUE(project_shift_id, env_id, name)
);
CREATE INDEX IF NOT EXISTS idx_shift_pipelines_project ON shift_pipelines(project_shift_id, env_id);

CREATE TABLE IF NOT EXISTS shift_task_nodes (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    session_id       TEXT NOT NULL,
    parent_id        TEXT NOT NULL DEFAULT '',
    step_order       INTEGER NOT NULL DEFAULT 0,
    title            TEXT NOT NULL,
    status           TEXT NOT NULL DEFAULT 'PENDING',
    driver_used      TEXT NOT NULL DEFAULT '',
    command_snippet  TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_shift_task_nodes_project ON shift_task_nodes(project_shift_id, session_id, step_order);

CREATE TABLE IF NOT EXISTS shift_touched_files (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    session_id       TEXT NOT NULL,
    file_path        TEXT NOT NULL,
    change_type      TEXT NOT NULL,
    git_diff_hash    TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    updated_at       INTEGER NOT NULL,
    UNIQUE(session_id, file_path)
);
CREATE INDEX IF NOT EXISTS idx_shift_touched_files_project ON shift_touched_files(project_shift_id, updated_at);
`

// MigrateV11 installs the original Shift schema in the caller's transaction.
func MigrateV11(tx *sql.Tx) error {
	_, err := tx.Exec(schemaV11)
	return err
}

const schemaV12 = `
CREATE TABLE IF NOT EXISTS project_repos (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    path             TEXT NOT NULL UNIQUE,
    name             TEXT NOT NULL,
    role             TEXT NOT NULL DEFAULT '',
    is_primary       INTEGER NOT NULL DEFAULT 0,
    added_at         INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_project_repos_project ON project_repos(project_shift_id, is_primary DESC, added_at ASC);

CREATE TABLE IF NOT EXISTS agent_work_logs (
    id               TEXT PRIMARY KEY,
    project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    session_id       TEXT NOT NULL DEFAULT '',
    repo_id          TEXT NOT NULL DEFAULT '',
    repo_name        TEXT NOT NULL DEFAULT '',
    driver           TEXT NOT NULL,
    event_type       TEXT NOT NULL,
    summary          TEXT NOT NULL,
    files_touched    TEXT NOT NULL DEFAULT '[]',
    detail           TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_work_logs_project ON agent_work_logs(project_shift_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_agent_work_logs_session ON agent_work_logs(session_id, created_at DESC);
`

func columnExistsTx(tx *sql.Tx, table, column string) (bool, error) {
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM pragma_table_info('`+table+`') WHERE name=?`, column).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func tableExistsTx(tx *sql.Tx, table string) (bool, error) {
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// MigrateV12 upgrades Shift tables and credentials within the caller's transaction.
func (s *Store) MigrateV12(tx *sql.Tx) error {
	if _, err := tx.Exec(schemaV12); err != nil {
		return err
	}
	// Migrate existing shift_bindings into project_repos (close rows before inserting because MaxOpenConns=1).
	if hasBindings, err := tableExistsTx(tx, "shift_bindings"); err == nil && hasBindings {
		type bindRow struct {
			projectID string
			workDir   string
			addedAt   int64
		}
		rows, err := tx.Query(`SELECT project_shift_id, work_dir, last_used_at FROM shift_bindings ORDER BY last_used_at DESC`)
		if err != nil {
			return err
		}
		var binds []bindRow
		for rows.Next() {
			var b bindRow
			if err := rows.Scan(&b.projectID, &b.workDir, &b.addedAt); err != nil {
				rows.Close()
				return err
			}
			binds = append(binds, b)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		primarySeen := map[string]bool{}
		for _, b := range binds {
			clean := filepath.Clean(strings.TrimSpace(b.workDir))
			if clean == "" || clean == "." {
				continue
			}
			isPrimary := 0
			if !primarySeen[b.projectID] {
				primarySeen[b.projectID] = true
				isPrimary = 1
			}
			name := filepath.Base(clean)
			if name == "" || name == "." || name == "/" {
				name = clean
			}
			if _, err := tx.Exec(`INSERT OR IGNORE INTO project_repos(id, project_shift_id, path, name, role, is_primary, added_at)
				VALUES(?, ?, ?, ?, '', ?, ?)`, shiftRandomID("repo"), b.projectID, clean, name, isPrimary, b.addedAt); err != nil {
				return err
			}
		}
	}

	// Rebuild shift_servers -> tag + requires_approval (no env_id FK).
	if hasTag, err := columnExistsTx(tx, "shift_servers", "tag"); err != nil {
		return err
	} else if !hasTag {
		type oldSrv struct {
			id, projectID, tag, name, host string
			port                           int
			sshUser, sshAlias, role        string
			deployPath, serviceName, notes string
			reqApproval                    int
		}
		rows, err := tx.Query(`SELECT s.id, s.project_shift_id, COALESCE(e.name, ''), s.name, s.host, s.port, s.ssh_user, s.ssh_alias, s.role, s.deploy_path, s.service_name, s.notes, COALESCE(e.requires_approval, 0)
			FROM shift_servers s LEFT JOIN shift_environments e ON e.id = s.env_id`)
		if err != nil {
			return err
		}
		var items []oldSrv
		for rows.Next() {
			var it oldSrv
			if err := rows.Scan(&it.id, &it.projectID, &it.tag, &it.name, &it.host, &it.port, &it.sshUser, &it.sshAlias, &it.role, &it.deployPath, &it.serviceName, &it.notes, &it.reqApproval); err != nil {
				rows.Close()
				return err
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if _, err := tx.Exec(`CREATE TABLE shift_servers_v12 (
			id                TEXT PRIMARY KEY,
			project_shift_id  TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
			tag               TEXT NOT NULL DEFAULT '',
			name              TEXT NOT NULL,
			host              TEXT NOT NULL,
			port              INTEGER NOT NULL DEFAULT 22,
			ssh_user          TEXT NOT NULL DEFAULT '',
			ssh_alias         TEXT NOT NULL DEFAULT '',
			role              TEXT NOT NULL DEFAULT 'app',
			deploy_path       TEXT NOT NULL DEFAULT '',
			service_name      TEXT NOT NULL DEFAULT '',
			notes             TEXT NOT NULL DEFAULT '',
			requires_approval INTEGER NOT NULL DEFAULT 0,
			UNIQUE(project_shift_id, name)
		)`); err != nil {
			return err
		}
		usedNames := map[string]bool{}
		for _, it := range items {
			name := it.name
			key := it.projectID + "\x00" + strings.ToLower(name)
			if usedNames[key] && it.tag != "" {
				name = it.name + "-" + it.tag
				key = it.projectID + "\x00" + strings.ToLower(name)
			}
			if usedNames[key] {
				name = it.name + "-" + it.id
			}
			usedNames[it.projectID+"\x00"+strings.ToLower(name)] = true
			if _, err := tx.Exec(`INSERT INTO shift_servers_v12(id, project_shift_id, tag, name, host, port, ssh_user, ssh_alias, role, deploy_path, service_name, notes, requires_approval)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				it.id, it.projectID, it.tag, name, it.host, it.port, it.sshUser, it.sshAlias, it.role, it.deployPath, it.serviceName, it.notes, it.reqApproval); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DROP TABLE shift_servers; ALTER TABLE shift_servers_v12 RENAME TO shift_servers;
			CREATE INDEX IF NOT EXISTS idx_shift_servers_project ON shift_servers(project_shift_id, tag);`); err != nil {
			return err
		}
	}

	// Rebuild shift_credentials -> tag + masked_preview (no env_id FK).
	if hasMasked, err := columnExistsTx(tx, "shift_credentials", "masked_preview"); err != nil {
		return err
	} else if !hasMasked {
		type oldCred struct {
			id, projectID, envID, tag, keyName, provider, exposePolicy string
			blob                                                       []byte
			updatedAt                                                  int64
		}
		rows, err := tx.Query(`SELECT c.id, c.project_shift_id, c.env_id, COALESCE(e.name, ''), c.key_name, c.provider, c.encrypted_value, c.expose_policy, c.updated_at
			FROM shift_credentials c LEFT JOIN shift_environments e ON e.id = c.env_id`)
		if err != nil {
			return err
		}
		var creds []oldCred
		for rows.Next() {
			var it oldCred
			if err := rows.Scan(&it.id, &it.projectID, &it.envID, &it.tag, &it.keyName, &it.provider, &it.blob, &it.exposePolicy, &it.updatedAt); err != nil {
				rows.Close()
				return err
			}
			creds = append(creds, it)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if _, err := tx.Exec(`CREATE TABLE shift_credentials_v12 (
			id               TEXT PRIMARY KEY,
			project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
			tag              TEXT NOT NULL DEFAULT '',
			key_name         TEXT NOT NULL,
			provider         TEXT NOT NULL DEFAULT '',
			encrypted_value  BLOB NOT NULL,
			masked_preview   TEXT NOT NULL DEFAULT '',
			expose_policy    TEXT NOT NULL DEFAULT 'INJECT_ONLY',
			updated_at       INTEGER NOT NULL,
			UNIQUE(project_shift_id, tag, key_name)
		)`); err != nil {
			return err
		}
		for _, it := range creds {
			encBlob := it.blob
			masked := "****"
			if len(s.credKey) == 32 {
				if plain, decErr := decryptCredentialValue(s.credKey, it.projectID, it.envID, it.keyName, it.blob); decErr == nil {
					masked = MaskSecretPreview(plain)
					if reEnc, encErr := encryptCredentialValue(s.credKey, it.projectID, it.tag, it.keyName, plain); encErr == nil {
						encBlob = reEnc
					}
				}
			}
			if _, err := tx.Exec(`INSERT OR IGNORE INTO shift_credentials_v12(id, project_shift_id, tag, key_name, provider, encrypted_value, masked_preview, expose_policy, updated_at)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				it.id, it.projectID, it.tag, it.keyName, it.provider, encBlob, masked, it.exposePolicy, it.updatedAt); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DROP TABLE shift_credentials; ALTER TABLE shift_credentials_v12 RENAME TO shift_credentials;
			CREATE INDEX IF NOT EXISTS idx_shift_creds_project ON shift_credentials(project_shift_id, tag);`); err != nil {
			return err
		}
	}

	// Rebuild shift_rules -> tag (no env_id FK).
	if hasTag, err := columnExistsTx(tx, "shift_rules", "tag"); err != nil {
		return err
	} else if !hasTag {
		type oldRule struct {
			id, projectID, tag, category, enforcement, pattern, text, fromPrompt string
			isActive                                                             int
			createdAt                                                            int64
		}
		rows, err := tx.Query(`SELECT r.id, r.project_shift_id, COALESCE(e.name, COALESCE(r.env_id, '')), r.category, r.enforcement, r.trigger_pattern, r.rule_text, r.is_active, r.created_from_prompt, r.created_at
			FROM shift_rules r LEFT JOIN shift_environments e ON e.id = r.env_id`)
		if err != nil {
			return err
		}
		var rules []oldRule
		for rows.Next() {
			var it oldRule
			if err := rows.Scan(&it.id, &it.projectID, &it.tag, &it.category, &it.enforcement, &it.pattern, &it.text, &it.isActive, &it.fromPrompt, &it.createdAt); err != nil {
				rows.Close()
				return err
			}
			rules = append(rules, it)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if _, err := tx.Exec(`CREATE TABLE shift_rules_v12 (
			id                  TEXT PRIMARY KEY,
			project_shift_id    TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
			tag                 TEXT NOT NULL DEFAULT '',
			category            TEXT NOT NULL DEFAULT 'WORKFLOW',
			enforcement         TEXT NOT NULL DEFAULT 'ADVISORY',
			trigger_pattern     TEXT NOT NULL DEFAULT '',
			rule_text           TEXT NOT NULL,
			is_active           INTEGER NOT NULL DEFAULT 1,
			created_from_prompt TEXT NOT NULL DEFAULT '',
			created_at          INTEGER NOT NULL
		)`); err != nil {
			return err
		}
		for _, it := range rules {
			if _, err := tx.Exec(`INSERT INTO shift_rules_v12(id, project_shift_id, tag, category, enforcement, trigger_pattern, rule_text, is_active, created_from_prompt, created_at)
				VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				it.id, it.projectID, it.tag, it.category, it.enforcement, it.pattern, it.text, it.isActive, it.fromPrompt, it.createdAt); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DROP TABLE shift_rules; ALTER TABLE shift_rules_v12 RENAME TO shift_rules;
			CREATE INDEX IF NOT EXISTS idx_shift_rules_project ON shift_rules(project_shift_id, is_active);`); err != nil {
			return err
		}
	}

	// Rebuild shift_pipelines -> tag + repo_id + server_name + requires_approval (no env_id FK).
	if hasTag, err := columnExistsTx(tx, "shift_pipelines", "tag"); err != nil {
		return err
	} else if !hasTag {
		type oldPipe struct {
			id, projectID, tag, name, desc, params, steps, rollback string
			reqApproval                                             int
		}
		rows, err := tx.Query(`SELECT p.id, p.project_shift_id, COALESCE(e.name, ''), p.name, p.description, p.pre_params_schema, p.ordered_steps, p.rollback_cmd, COALESCE(e.requires_approval, 0)
			FROM shift_pipelines p LEFT JOIN shift_environments e ON e.id = p.env_id`)
		if err != nil {
			return err
		}
		var pipes []oldPipe
		for rows.Next() {
			var it oldPipe
			if err := rows.Scan(&it.id, &it.projectID, &it.tag, &it.name, &it.desc, &it.params, &it.steps, &it.rollback, &it.reqApproval); err != nil {
				rows.Close()
				return err
			}
			pipes = append(pipes, it)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		if _, err := tx.Exec(`CREATE TABLE shift_pipelines_v12 (
			id                TEXT PRIMARY KEY,
			project_shift_id  TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
			tag               TEXT NOT NULL DEFAULT '',
			name              TEXT NOT NULL,
			description       TEXT NOT NULL DEFAULT '',
			repo_id           TEXT NOT NULL DEFAULT '',
			server_name       TEXT NOT NULL DEFAULT '',
			pre_params_schema TEXT NOT NULL DEFAULT '[]',
			ordered_steps     TEXT NOT NULL DEFAULT '[]',
			rollback_cmd      TEXT NOT NULL DEFAULT '',
			requires_approval INTEGER NOT NULL DEFAULT 0,
			UNIQUE(project_shift_id, name)
		)`); err != nil {
			return err
		}
		usedNames := map[string]bool{}
		for _, it := range pipes {
			name := it.name
			key := it.projectID + "\x00" + strings.ToLower(name)
			if usedNames[key] && it.tag != "" {
				name = it.name + "-" + it.tag
				key = it.projectID + "\x00" + strings.ToLower(name)
			}
			if usedNames[key] {
				name = it.name + "-" + it.id
			}
			usedNames[it.projectID+"\x00"+strings.ToLower(name)] = true
			if _, err := tx.Exec(`INSERT INTO shift_pipelines_v12(id, project_shift_id, tag, name, description, repo_id, server_name, pre_params_schema, ordered_steps, rollback_cmd, requires_approval)
				VALUES(?, ?, ?, ?, ?, '', '', ?, ?, ?, ?)`,
				it.id, it.projectID, it.tag, name, it.desc, it.params, it.steps, it.rollback, it.reqApproval); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DROP TABLE shift_pipelines; ALTER TABLE shift_pipelines_v12 RENAME TO shift_pipelines;
			CREATE INDEX IF NOT EXISTS idx_shift_pipelines_project ON shift_pipelines(project_shift_id, tag);`); err != nil {
			return err
		}
	}

	// Abolish standalone workspaces & shift_environments tables cleanly.
	if _, err := tx.Exec(`DROP TABLE IF EXISTS shift_environments; DROP TABLE IF EXISTS workspaces;`); err != nil {
		return err
	}
	if err := ensureSkillsTx(tx); err != nil {
		return err
	}
	return nil
}

func shiftRandomID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// --- Shift Models ---------------------------------------------------------

type ShiftProject struct {
	ProjectShiftID string
	Name           string
	Description    string
	GitRemoteURL   string
	DefaultEnv     string
	ProfileJSON    string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type ProjectRepo struct {
	ID             string
	ProjectShiftID string
	Path           string
	Name           string
	Role           string
	IsPrimary      bool
	AddedAt        time.Time
}

type AgentWorkLog struct {
	ID             string
	ProjectShiftID string
	SessionID      string
	RepoID         string
	RepoName       string
	Driver         string
	EventType      string // CODE_EDIT | TURN_DONE | HANDOFF | PIPELINE_RUN | RULE_ADDED | DECISION_ADDED | GIT_COMMIT
	Summary        string
	FilesTouched   []string
	Detail         string
	CreatedAt      time.Time
}

type ShiftBinding struct {
	ID             string
	ProjectShiftID string
	WorkDir        string
	LastUsedAt     time.Time
}

type ShiftServer struct {
	ID               string
	ProjectShiftID   string
	Tag              string
	Name             string
	Host             string
	Port             int
	SSHUser          string
	SSHAlias         string
	Role             string
	DeployPath       string
	ServiceName      string
	Notes            string
	RequiresApproval bool
}

type ShiftCredentialMeta struct {
	ID             string
	ProjectShiftID string
	Tag            string
	KeyName        string
	Provider       string
	ExposePolicy   string
	MaskedPreview  string
	UpdatedAt      time.Time
}

type ShiftRule struct {
	ID                string
	ProjectShiftID    string
	Tag               string // optional free-form tag; empty applies project-wide
	Category          string // CODE_STYLE | SECURITY | WORKFLOW | FORBIDDEN | MUST | MUST_NOT | PREFER
	Enforcement       string // ADVISORY | STRICT_BLOCK | INFO | WARN | BLOCK
	TriggerPattern    string
	RuleText          string
	IsActive          bool
	CreatedFromPrompt string
	CreatedAt         time.Time
}

type ShiftDecision struct {
	ID             string
	ProjectShiftID string
	Topic          string
	Choice         string
	Rationale      string
	Status         string // active | superseded
	SupersededBy   string
	CreatedAt      time.Time
}

type ShiftPipeline struct {
	ID               string
	ProjectShiftID   string
	Tag              string
	Name             string
	Description      string
	RepoID           string
	ServerName       string
	PreParamsSchema  string
	OrderedSteps     string
	RollbackCmd      string
	RequiresApproval bool
}

type ShiftTaskNode struct {
	ID             string
	ProjectShiftID string
	SessionID      string
	ParentID       string
	StepOrder      int
	Title          string
	Status         string // PENDING | RUNNING | COMPLETED | FAILED
	DriverUsed     string
	CommandSnippet string
	Summary        string
	UpdatedAt      time.Time
}

type ShiftTouchedFile struct {
	ID             string
	ProjectShiftID string
	SessionID      string
	FilePath       string
	ChangeType     string // MODIFIED | ADDED | DELETED | UNTRACKED
	GitDiffHash    string
	Summary        string
	UpdatedAt      time.Time
}

// --- Projects & Bindings --------------------------------------------------

var ErrShiftProjectNameConflict = errors.New("shift: project name already exists")

func (s *Store) CreateShiftProject(ctx context.Context, p ShiftProject) (ShiftProject, error) {
	if strings.TrimSpace(p.Name) == "" {
		return ShiftProject{}, errors.New("shift: project name is required")
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.ProjectShiftID == "" {
		p.ProjectShiftID = shiftRandomID("shf")
	}
	if strings.TrimSpace(p.DefaultEnv) == "" {
		p.DefaultEnv = "dev"
	}
	if strings.TrimSpace(p.ProfileJSON) == "" {
		p.ProfileJSON = "{}"
	}
	now := time.Now()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now

	if _, existing, err := s.GetShiftProjectByName(ctx, p.Name); err == nil && existing {
		return ShiftProject{}, fmt.Errorf("%w: %s", ErrShiftProjectNameConflict, p.Name)
	}

	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_projects(project_shift_id, name, description, git_remote_url, default_env, profile_json, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ProjectShiftID, p.Name, p.Description, p.GitRemoteURL, p.DefaultEnv, p.ProfileJSON, p.CreatedAt.UnixMilli(), p.UpdatedAt.UnixMilli())
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return ShiftProject{}, fmt.Errorf("%w: %s", ErrShiftProjectNameConflict, p.Name)
		}
		return ShiftProject{}, err
	}
	return p, nil
}

func (s *Store) GetShiftProject(ctx context.Context, projectShiftID string) (ShiftProject, bool, error) {
	return s.scanOneShiftProject(ctx, `SELECT project_shift_id, name, description, git_remote_url, default_env, profile_json, created_at, updated_at
		FROM shift_projects WHERE project_shift_id = ?`, strings.TrimSpace(projectShiftID))
}

func (s *Store) GetShiftProjectByName(ctx context.Context, name string) (ShiftProject, bool, error) {
	return s.scanOneShiftProject(ctx, `SELECT project_shift_id, name, description, git_remote_url, default_env, profile_json, created_at, updated_at
		FROM shift_projects WHERE LOWER(name) = LOWER(?)`, strings.TrimSpace(name))
}

func (s *Store) scanOneShiftProject(ctx context.Context, q string, arg any) (ShiftProject, bool, error) {
	var p ShiftProject
	var created, updated int64
	err := s.db.QueryRowContext(ctx, q, arg).Scan(
		&p.ProjectShiftID, &p.Name, &p.Description, &p.GitRemoteURL, &p.DefaultEnv, &p.ProfileJSON, &created, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftProject{}, false, nil
	}
	if err != nil {
		return ShiftProject{}, false, err
	}
	p.CreatedAt = time.UnixMilli(created)
	p.UpdatedAt = time.UnixMilli(updated)
	return p, true, nil
}

func (s *Store) ListShiftProjects(ctx context.Context) ([]ShiftProject, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_shift_id, name, description, git_remote_url, default_env, profile_json, created_at, updated_at
		FROM shift_projects ORDER BY updated_at DESC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftProject
	for rows.Next() {
		var p ShiftProject
		var created, updated int64
		if err := rows.Scan(&p.ProjectShiftID, &p.Name, &p.Description, &p.GitRemoteURL, &p.DefaultEnv, &p.ProfileJSON, &created, &updated); err != nil {
			return nil, err
		}
		p.CreatedAt = time.UnixMilli(created)
		p.UpdatedAt = time.UnixMilli(updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateShiftProjectProfile(ctx context.Context, projectShiftID, gitRemoteURL, profileJSON, defaultEnv string) error {
	nowMs := time.Now().UnixMilli()
	setCols := []string{"updated_at = ?"}
	args := []any{nowMs}
	if gitRemoteURL != "" {
		setCols = append(setCols, "git_remote_url = ?")
		args = append(args, gitRemoteURL)
	}
	if profileJSON != "" {
		setCols = append(setCols, "profile_json = ?")
		args = append(args, profileJSON)
	}
	if defaultEnv != "" {
		setCols = append(setCols, "default_env = ?")
		args = append(args, defaultEnv)
	}
	args = append(args, projectShiftID)
	_, err := s.db.ExecContext(ctx, `UPDATE shift_projects SET `+strings.Join(setCols, ", ")+` WHERE project_shift_id = ?`, args...)
	return err
}

func (s *Store) UpdateShiftProject(ctx context.Context, projectShiftID, name, description, gitRemoteURL, profileJSON string) error {
	nowMs := time.Now().UnixMilli()
	setCols := []string{"updated_at = ?"}
	args := []any{nowMs}
	if strings.TrimSpace(name) != "" {
		if existing, found, err := s.GetShiftProjectByName(ctx, name); err == nil && found && existing.ProjectShiftID != projectShiftID {
			return fmt.Errorf("%w: %s", ErrShiftProjectNameConflict, name)
		}
		setCols = append(setCols, "name = ?")
		args = append(args, strings.TrimSpace(name))
	}
	if description != "" {
		setCols = append(setCols, "description = ?")
		args = append(args, description)
	}
	if gitRemoteURL != "" {
		setCols = append(setCols, "git_remote_url = ?")
		args = append(args, gitRemoteURL)
	}
	if profileJSON != "" {
		setCols = append(setCols, "profile_json = ?")
		args = append(args, profileJSON)
	}
	args = append(args, projectShiftID)
	_, err := s.db.ExecContext(ctx, `UPDATE shift_projects SET `+strings.Join(setCols, ", ")+` WHERE project_shift_id = ?`, args...)
	return err
}

func (s *Store) DeleteShiftProject(ctx context.Context, projectShiftID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shift_projects WHERE project_shift_id = ?`, strings.TrimSpace(projectShiftID))
	return err
}

func (s *Store) BindWorkDirToProject(ctx context.Context, projectShiftID, workDir string) (ShiftBinding, error) {
	if strings.TrimSpace(projectShiftID) == "" || strings.TrimSpace(workDir) == "" {
		return ShiftBinding{}, errors.New("shift: project_shift_id and work_dir are required")
	}
	clean := filepath.Clean(strings.TrimSpace(workDir))
	now := time.Now()
	b := ShiftBinding{
		ID:             shiftRandomID("bind"),
		ProjectShiftID: projectShiftID,
		WorkDir:        clean,
		LastUsedAt:     now,
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_bindings(id, project_shift_id, work_dir, last_used_at)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(work_dir) DO UPDATE SET project_shift_id = excluded.project_shift_id, last_used_at = excluded.last_used_at`,
		b.ID, b.ProjectShiftID, b.WorkDir, b.LastUsedAt.UnixMilli())
	if err != nil {
		return ShiftBinding{}, err
	}
	// Keep project_repos in sync so Project-Centric queries resolve bound directories uniformly.
	if _, err := s.AddProjectRepo(ctx, ProjectRepo{
		ProjectShiftID: projectShiftID,
		Path:           clean,
		Name:           filepath.Base(clean),
	}); err != nil {
		return ShiftBinding{}, err
	}
	saved, ok, err := s.GetShiftBindingByWorkDir(ctx, clean)
	if err != nil {
		return ShiftBinding{}, err
	}
	if ok {
		return saved, nil
	}
	return b, nil
}

func (s *Store) UnbindWorkDir(ctx context.Context, workDir string) error {
	clean := filepath.Clean(strings.TrimSpace(workDir))
	if _, err := s.db.ExecContext(ctx, `DELETE FROM project_repos WHERE path = ?`, clean); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM shift_bindings WHERE work_dir = ? OR work_dir = ?`, workDir, clean)
	return err
}

func (s *Store) GetShiftBindingByWorkDir(ctx context.Context, workDir string) (ShiftBinding, bool, error) {
	var b ShiftBinding
	var lastUsed int64
	err := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, work_dir, last_used_at FROM shift_bindings WHERE work_dir = ?`, workDir).
		Scan(&b.ID, &b.ProjectShiftID, &b.WorkDir, &lastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftBinding{}, false, nil
	}
	if err != nil {
		return ShiftBinding{}, false, err
	}
	b.LastUsedAt = time.UnixMilli(lastUsed)
	return b, true, nil
}

func (s *Store) ListShiftBindingsByProject(ctx context.Context, projectShiftID string) ([]ShiftBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_shift_id, work_dir, last_used_at FROM shift_bindings
		WHERE project_shift_id = ? ORDER BY last_used_at DESC`, projectShiftID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftBinding
	for rows.Next() {
		var b ShiftBinding
		var lastUsed int64
		if err := rows.Scan(&b.ID, &b.ProjectShiftID, &b.WorkDir, &lastUsed); err != nil {
			return nil, err
		}
		b.LastUsedAt = time.UnixMilli(lastUsed)
		out = append(out, b)
	}
	return out, rows.Err()
}

// --- Servers & Tag-Based Encrypted Credentials ----------------------------

// MaskSecretPreview produces a safe display preview (e.g., "sk-****9f2a") without leaking secrets.
func MaskSecretPreview(plaintext string) string {
	n := len(plaintext)
	if n == 0 {
		return ""
	}
	if n <= 4 {
		return "****"
	}
	if n <= 8 {
		return plaintext[:1] + "****" + plaintext[n-1:]
	}
	return plaintext[:3] + "****" + plaintext[n-4:]
}

func (s *Store) UpsertShiftServer(ctx context.Context, srv ShiftServer) (ShiftServer, error) {
	if strings.TrimSpace(srv.ProjectShiftID) == "" || strings.TrimSpace(srv.Name) == "" {
		return ShiftServer{}, errors.New("shift: project_shift_id and server name are required")
	}
	if srv.ID == "" {
		srv.ID = shiftRandomID("srv")
	}
	if srv.Port <= 0 {
		srv.Port = 22
	}
	if srv.Role == "" {
		srv.Role = "app"
	}
	srv.Tag = strings.TrimSpace(srv.Tag)
	srv.Name = strings.TrimSpace(srv.Name)
	reqInt := 0
	if srv.RequiresApproval {
		reqInt = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_servers(id, project_shift_id, tag, name, host, port, ssh_user, ssh_alias, role, deploy_path, service_name, notes, requires_approval)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project_shift_id, name) DO UPDATE SET
		tag = excluded.tag, host = excluded.host, port = excluded.port, ssh_user = excluded.ssh_user, ssh_alias = excluded.ssh_alias,
		role = excluded.role, deploy_path = excluded.deploy_path, service_name = excluded.service_name,
		notes = excluded.notes, requires_approval = excluded.requires_approval`,
		srv.ID, srv.ProjectShiftID, srv.Tag, srv.Name, srv.Host, srv.Port, srv.SSHUser, srv.SSHAlias, srv.Role, srv.DeployPath, srv.ServiceName, srv.Notes, reqInt)
	if err != nil {
		return ShiftServer{}, err
	}
	var saved ShiftServer
	var reqOut int
	if qErr := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, tag, name, host, port, ssh_user, ssh_alias, role, deploy_path, service_name, notes, requires_approval
		FROM shift_servers WHERE project_shift_id = ? AND name = ?`, srv.ProjectShiftID, srv.Name).
		Scan(&saved.ID, &saved.ProjectShiftID, &saved.Tag, &saved.Name, &saved.Host, &saved.Port,
			&saved.SSHUser, &saved.SSHAlias, &saved.Role, &saved.DeployPath, &saved.ServiceName, &saved.Notes, &reqOut); qErr == nil {
		saved.RequiresApproval = reqOut != 0
		return saved, nil
	}
	return srv, nil
}

func (s *Store) ListShiftServers(ctx context.Context, projectShiftID, tagFilter string) ([]ShiftServer, error) {
	var (
		rows *sql.Rows
		err  error
	)
	tagFilter = strings.TrimSpace(tagFilter)
	if tagFilter != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, tag, name, host, port, ssh_user, ssh_alias, role, deploy_path, service_name, notes, requires_approval
			FROM shift_servers WHERE project_shift_id = ? AND (tag = ? OR tag = '') ORDER BY tag, name`, projectShiftID, tagFilter)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, tag, name, host, port, ssh_user, ssh_alias, role, deploy_path, service_name, notes, requires_approval
			FROM shift_servers WHERE project_shift_id = ? ORDER BY tag, name`, projectShiftID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftServer
	for rows.Next() {
		var srv ShiftServer
		var reqInt int
		if err := rows.Scan(&srv.ID, &srv.ProjectShiftID, &srv.Tag, &srv.Name, &srv.Host, &srv.Port,
			&srv.SSHUser, &srv.SSHAlias, &srv.Role, &srv.DeployPath, &srv.ServiceName, &srv.Notes, &reqInt); err != nil {
			return nil, err
		}
		srv.RequiresApproval = reqInt != 0
		out = append(out, srv)
	}
	return out, rows.Err()
}

func (s *Store) GetShiftServerByName(ctx context.Context, projectShiftID, name string) (ShiftServer, bool, error) {
	var srv ShiftServer
	var reqInt int
	err := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, tag, name, host, port, ssh_user, ssh_alias, role, deploy_path, service_name, notes, requires_approval
		FROM shift_servers WHERE project_shift_id = ? AND LOWER(name) = LOWER(?)`, projectShiftID, strings.TrimSpace(name)).
		Scan(&srv.ID, &srv.ProjectShiftID, &srv.Tag, &srv.Name, &srv.Host, &srv.Port,
			&srv.SSHUser, &srv.SSHAlias, &srv.Role, &srv.DeployPath, &srv.ServiceName, &srv.Notes, &reqInt)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftServer{}, false, nil
	}
	if err != nil {
		return ShiftServer{}, false, err
	}
	srv.RequiresApproval = reqInt != 0
	return srv, true, nil
}

func (s *Store) DeleteShiftServer(ctx context.Context, projectShiftID, idOrName string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shift_servers WHERE project_shift_id = ? AND (id = ? OR LOWER(name) = LOWER(?))`,
		projectShiftID, idOrName, strings.TrimSpace(idOrName))
	return err
}

func credAAD(projectID, tag, keyName string) []byte {
	return []byte(projectID + "\x00" + strings.TrimSpace(tag) + "\x00" + keyName)
}

func encryptCredentialValue(key []byte, projectID, tag, keyName, plaintext string) ([]byte, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, []byte(plaintext), credAAD(projectID, tag, keyName)), nil
}

func decryptCredentialValue(key []byte, projectID, tag, keyName string, ciphertext []byte) (string, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return "", err
	}
	ns := aead.NonceSize()
	if len(ciphertext) < ns {
		return "", errors.New("shift: corrupt credential ciphertext")
	}
	plain, err := aead.Open(nil, ciphertext[:ns], ciphertext[ns:], credAAD(projectID, tag, keyName))
	if err != nil {
		return "", fmt.Errorf("shift: decrypt credential %s: %w", keyName, err)
	}
	return string(plain), nil
}

func (s *Store) SetShiftCredential(ctx context.Context, projectShiftID, tag, keyName, provider, exposePolicy, plaintextValue string) error {
	key, err := s.credentialSecretKey()
	if err != nil {
		return err
	}
	tag = strings.TrimSpace(tag)
	keyName = strings.TrimSpace(keyName)
	if keyName == "" {
		return errors.New("shift: credential key_name is required")
	}
	if strings.TrimSpace(exposePolicy) == "" {
		exposePolicy = "INJECT_ONLY"
	}
	enc, err := encryptCredentialValue(key, projectShiftID, tag, keyName, plaintextValue)
	if err != nil {
		return err
	}
	masked := MaskSecretPreview(plaintextValue)
	nowMs := time.Now().UnixMilli()
	_, err = s.db.ExecContext(ctx, `INSERT INTO shift_credentials(id, project_shift_id, tag, key_name, provider, encrypted_value, masked_preview, expose_policy, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project_shift_id, tag, key_name) DO UPDATE SET
		provider = CASE WHEN excluded.provider != '' THEN excluded.provider ELSE shift_credentials.provider END,
		encrypted_value = excluded.encrypted_value,
		masked_preview = excluded.masked_preview,
		expose_policy = excluded.expose_policy,
		updated_at = excluded.updated_at`,
		shiftRandomID("cred"), projectShiftID, tag, keyName, provider, enc, masked, exposePolicy, nowMs)
	return err
}

func (s *Store) ListShiftCredentialsMeta(ctx context.Context, projectShiftID, tagFilter string) ([]ShiftCredentialMeta, error) {
	var (
		rows *sql.Rows
		err  error
	)
	tagFilter = strings.TrimSpace(tagFilter)
	if tagFilter != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, tag, key_name, provider, expose_policy, masked_preview, updated_at
			FROM shift_credentials WHERE project_shift_id = ? AND (tag = ? OR tag = '') ORDER BY tag, key_name`, projectShiftID, tagFilter)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, tag, key_name, provider, expose_policy, masked_preview, updated_at
			FROM shift_credentials WHERE project_shift_id = ? ORDER BY tag, key_name`, projectShiftID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftCredentialMeta
	for rows.Next() {
		var m ShiftCredentialMeta
		var upd int64
		if err := rows.Scan(&m.ID, &m.ProjectShiftID, &m.Tag, &m.KeyName, &m.Provider, &m.ExposePolicy, &m.MaskedPreview, &upd); err != nil {
			return nil, err
		}
		m.UpdatedAt = time.UnixMilli(upd)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) DecryptShiftCredentialsByTag(ctx context.Context, projectShiftID, tagFilter string) (map[string]string, error) {
	key, err := s.credentialSecretKey()
	if err != nil {
		return nil, err
	}
	tagFilter = strings.TrimSpace(tagFilter)
	var (
		rows *sql.Rows
	)
	if tagFilter != "" {
		// Global (tag='') first, then tag-specific overrides so tagged runs win deterministically.
		rows, err = s.db.QueryContext(ctx, `SELECT tag, key_name, encrypted_value FROM shift_credentials
			WHERE project_shift_id = ? AND (tag = '' OR tag = ?) ORDER BY CASE WHEN tag = '' THEN 0 ELSE 1 END, key_name`,
			projectShiftID, tagFilter)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT tag, key_name, encrypted_value FROM shift_credentials
			WHERE project_shift_id = ? ORDER BY CASE WHEN tag = '' THEN 0 ELSE 1 END, tag, key_name`,
			projectShiftID)
	}
	if err != nil {
		return nil, err
	}
	type encRow struct {
		tag     string
		keyName string
		blob    []byte
	}
	var items []encRow
	for rows.Next() {
		var it encRow
		if err := rows.Scan(&it.tag, &it.keyName, &it.blob); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	out := make(map[string]string, len(items))
	for _, it := range items {
		val, err := decryptCredentialValue(key, projectShiftID, it.tag, it.keyName, it.blob)
		if err != nil {
			return nil, err
		}
		out[it.keyName] = val
	}
	return out, nil
}

func (s *Store) DeleteShiftCredential(ctx context.Context, projectShiftID, tag, keyName string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shift_credentials WHERE project_shift_id = ? AND tag = ? AND key_name = ?`,
		projectShiftID, strings.TrimSpace(tag), keyName)
	return err
}

func (s *Store) DeleteShiftCredentialByID(ctx context.Context, projectShiftID, credID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shift_credentials WHERE project_shift_id = ? AND id = ?`,
		projectShiftID, strings.TrimSpace(credID))
	return err
}

// --- Rules, Decisions & Pipelines -----------------------------------------

func (s *Store) AddShiftRule(ctx context.Context, r ShiftRule) (ShiftRule, error) {
	if strings.TrimSpace(r.ProjectShiftID) == "" || strings.TrimSpace(r.RuleText) == "" {
		return ShiftRule{}, errors.New("shift: project_shift_id and rule_text are required")
	}
	if r.ID == "" {
		r.ID = shiftRandomID("rule")
	}
	if strings.TrimSpace(r.Category) == "" {
		r.Category = "WORKFLOW"
	}
	if strings.TrimSpace(r.Enforcement) == "" {
		r.Enforcement = "ADVISORY"
	}
	r.IsActive = true
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	r.Tag = strings.TrimSpace(r.Tag)
	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_rules(id, project_shift_id, tag, category, enforcement, trigger_pattern, rule_text, is_active, created_from_prompt, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
		tag = excluded.tag, category = excluded.category, enforcement = excluded.enforcement,
		trigger_pattern = excluded.trigger_pattern, rule_text = excluded.rule_text`,
		r.ID, r.ProjectShiftID, r.Tag, strings.ToUpper(r.Category), strings.ToUpper(r.Enforcement), r.TriggerPattern, strings.TrimSpace(r.RuleText), r.CreatedFromPrompt, r.CreatedAt.UnixMilli())
	return r, err
}

func (s *Store) ListShiftRules(ctx context.Context, projectShiftID, tagFilter string, activeOnly bool) ([]ShiftRule, error) {
	query := `SELECT id, project_shift_id, tag, category, enforcement, trigger_pattern, rule_text, is_active, created_from_prompt, created_at
		FROM shift_rules WHERE project_shift_id = ?`
	args := []any{projectShiftID}
	if activeOnly {
		query += ` AND is_active = 1`
	}
	if strings.TrimSpace(tagFilter) != "" {
		query += ` AND (tag = '' OR tag = ?)`
		args = append(args, strings.TrimSpace(tagFilter))
	}
	query += ` ORDER BY enforcement DESC, created_at ASC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftRule
	for rows.Next() {
		var r ShiftRule
		var activeInt int
		var created int64
		if err := rows.Scan(&r.ID, &r.ProjectShiftID, &r.Tag, &r.Category, &r.Enforcement, &r.TriggerPattern,
			&r.RuleText, &activeInt, &r.CreatedFromPrompt, &created); err != nil {
			return nil, err
		}
		r.IsActive = activeInt != 0
		r.CreatedAt = time.UnixMilli(created)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetShiftRule(ctx context.Context, projectShiftID, ruleID string) (ShiftRule, bool, error) {
	var r ShiftRule
	var activeInt int
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, tag, category, enforcement, trigger_pattern, rule_text, is_active, created_from_prompt, created_at
		FROM shift_rules WHERE project_shift_id = ? AND id = ?`, projectShiftID, ruleID).
		Scan(&r.ID, &r.ProjectShiftID, &r.Tag, &r.Category, &r.Enforcement, &r.TriggerPattern,
			&r.RuleText, &activeInt, &r.CreatedFromPrompt, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftRule{}, false, nil
	}
	if err != nil {
		return ShiftRule{}, false, err
	}
	r.IsActive = activeInt != 0
	r.CreatedAt = time.UnixMilli(created)
	return r, true, nil
}

func (s *Store) DeactivateShiftRule(ctx context.Context, projectShiftID, ruleID string) error {
	return s.SetShiftRuleActive(ctx, projectShiftID, ruleID, false)
}

func (s *Store) SetShiftRuleActive(ctx context.Context, projectShiftID, ruleID string, active bool) error {
	activeInt := 0
	if active {
		activeInt = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE shift_rules SET is_active = ? WHERE project_shift_id = ? AND id = ?`, activeInt, projectShiftID, ruleID)
	return err
}

func (s *Store) DeleteShiftRule(ctx context.Context, projectShiftID, ruleID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shift_rules WHERE project_shift_id = ? AND id = ?`, projectShiftID, ruleID)
	return err
}

func (s *Store) RecordShiftDecision(ctx context.Context, d ShiftDecision, deprecatesID string) (ShiftDecision, error) {
	if strings.TrimSpace(d.ProjectShiftID) == "" || strings.TrimSpace(d.Topic) == "" || strings.TrimSpace(d.Choice) == "" {
		return ShiftDecision{}, errors.New("shift: project_shift_id, topic, and choice are required")
	}
	if d.ID == "" {
		d.ID = shiftRandomID("dec")
	}
	d.Status = "active"
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ShiftDecision{}, err
	}
	defer tx.Rollback()

	if strings.TrimSpace(deprecatesID) != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE shift_decisions SET status = 'superseded', superseded_by = ?
			WHERE project_shift_id = ? AND id = ?`, d.ID, d.ProjectShiftID, deprecatesID); err != nil {
			return ShiftDecision{}, err
		}
	}
	// Supersede prior active decisions with the exact same topic (case-insensitive).
	if _, err := tx.ExecContext(ctx, `UPDATE shift_decisions SET status = 'superseded', superseded_by = ?
		WHERE project_shift_id = ? AND status = 'active' AND LOWER(topic) = LOWER(?)`, d.ID, d.ProjectShiftID, strings.TrimSpace(d.Topic)); err != nil {
		return ShiftDecision{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO shift_decisions(id, project_shift_id, topic, choice, rationale, status, superseded_by, created_at)
		VALUES(?, ?, ?, ?, ?, 'active', '', ?)`,
		d.ID, d.ProjectShiftID, strings.TrimSpace(d.Topic), strings.TrimSpace(d.Choice), strings.TrimSpace(d.Rationale), d.CreatedAt.UnixMilli()); err != nil {
		return ShiftDecision{}, err
	}
	if err := tx.Commit(); err != nil {
		return ShiftDecision{}, err
	}
	return d, nil
}

func (s *Store) ListShiftDecisions(ctx context.Context, projectShiftID string, activeOnly bool) ([]ShiftDecision, error) {
	query := `SELECT id, project_shift_id, topic, choice, rationale, status, superseded_by, created_at
		FROM shift_decisions WHERE project_shift_id = ?`
	if activeOnly {
		query += ` AND status = 'active'`
	}
	query += ` ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, query, projectShiftID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftDecision
	for rows.Next() {
		var d ShiftDecision
		var created int64
		if err := rows.Scan(&d.ID, &d.ProjectShiftID, &d.Topic, &d.Choice, &d.Rationale, &d.Status, &d.SupersededBy, &created); err != nil {
			return nil, err
		}
		d.CreatedAt = time.UnixMilli(created)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetShiftDecision(ctx context.Context, projectShiftID, decisionID string) (ShiftDecision, bool, error) {
	var d ShiftDecision
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, topic, choice, rationale, status, superseded_by, created_at
		FROM shift_decisions WHERE project_shift_id = ? AND id = ?`, projectShiftID, decisionID).
		Scan(&d.ID, &d.ProjectShiftID, &d.Topic, &d.Choice, &d.Rationale, &d.Status, &d.SupersededBy, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftDecision{}, false, nil
	}
	if err != nil {
		return ShiftDecision{}, false, err
	}
	d.CreatedAt = time.UnixMilli(created)
	return d, true, nil
}

func (s *Store) UpsertShiftPipeline(ctx context.Context, p ShiftPipeline) (ShiftPipeline, error) {
	if strings.TrimSpace(p.ProjectShiftID) == "" || strings.TrimSpace(p.Name) == "" {
		return ShiftPipeline{}, errors.New("shift: project_shift_id and pipeline name are required")
	}
	if p.ID == "" {
		p.ID = shiftRandomID("pipe")
	}
	if strings.TrimSpace(p.PreParamsSchema) == "" {
		p.PreParamsSchema = "[]"
	}
	if strings.TrimSpace(p.OrderedSteps) == "" {
		p.OrderedSteps = "[]"
	}
	p.Tag = strings.TrimSpace(p.Tag)
	p.Name = strings.TrimSpace(p.Name)
	reqInt := 0
	if p.RequiresApproval {
		reqInt = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_pipelines(id, project_shift_id, tag, name, description, repo_id, server_name, pre_params_schema, ordered_steps, rollback_cmd, requires_approval)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project_shift_id, name) DO UPDATE SET
		tag = excluded.tag, description = excluded.description, repo_id = excluded.repo_id, server_name = excluded.server_name,
		pre_params_schema = excluded.pre_params_schema, ordered_steps = excluded.ordered_steps,
		rollback_cmd = excluded.rollback_cmd, requires_approval = excluded.requires_approval`,
		p.ID, p.ProjectShiftID, p.Tag, p.Name, p.Description, p.RepoID, p.ServerName, p.PreParamsSchema, p.OrderedSteps, p.RollbackCmd, reqInt)
	if err != nil {
		return ShiftPipeline{}, err
	}
	saved, ok, err := s.GetShiftPipeline(ctx, p.ProjectShiftID, p.Name)
	if err != nil {
		return ShiftPipeline{}, err
	}
	if ok {
		return saved, nil
	}
	return p, nil
}

func (s *Store) GetShiftPipeline(ctx context.Context, projectShiftID, idOrName string) (ShiftPipeline, bool, error) {
	var p ShiftPipeline
	var reqInt int
	err := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, tag, name, description, repo_id, server_name, pre_params_schema, ordered_steps, rollback_cmd, requires_approval
		FROM shift_pipelines WHERE project_shift_id = ? AND (id = ? OR LOWER(name) = LOWER(?))`,
		projectShiftID, strings.TrimSpace(idOrName), strings.TrimSpace(idOrName)).
		Scan(&p.ID, &p.ProjectShiftID, &p.Tag, &p.Name, &p.Description, &p.RepoID, &p.ServerName, &p.PreParamsSchema, &p.OrderedSteps, &p.RollbackCmd, &reqInt)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftPipeline{}, false, nil
	}
	if err != nil {
		return ShiftPipeline{}, false, err
	}
	p.RequiresApproval = reqInt != 0
	return p, true, nil
}

func (s *Store) GetShiftPipelineByID(ctx context.Context, projectShiftID, pipelineID string) (ShiftPipeline, bool, error) {
	var p ShiftPipeline
	var reqInt int
	err := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, tag, name, description, repo_id, server_name, pre_params_schema, ordered_steps, rollback_cmd, requires_approval
		FROM shift_pipelines WHERE project_shift_id = ? AND id = ?`,
		projectShiftID, strings.TrimSpace(pipelineID)).
		Scan(&p.ID, &p.ProjectShiftID, &p.Tag, &p.Name, &p.Description, &p.RepoID, &p.ServerName, &p.PreParamsSchema, &p.OrderedSteps, &p.RollbackCmd, &reqInt)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftPipeline{}, false, nil
	}
	if err != nil {
		return ShiftPipeline{}, false, err
	}
	p.RequiresApproval = reqInt != 0
	return p, true, nil
}

func (s *Store) ListShiftPipelines(ctx context.Context, projectShiftID, tagFilter string) ([]ShiftPipeline, error) {
	var (
		rows *sql.Rows
		err  error
	)
	tagFilter = strings.TrimSpace(tagFilter)
	if tagFilter != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, tag, name, description, repo_id, server_name, pre_params_schema, ordered_steps, rollback_cmd, requires_approval
			FROM shift_pipelines WHERE project_shift_id = ? AND (tag = '' OR tag = ?) ORDER BY name`, projectShiftID, tagFilter)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, tag, name, description, repo_id, server_name, pre_params_schema, ordered_steps, rollback_cmd, requires_approval
			FROM shift_pipelines WHERE project_shift_id = ? ORDER BY tag, name`, projectShiftID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftPipeline
	for rows.Next() {
		var p ShiftPipeline
		var reqInt int
		if err := rows.Scan(&p.ID, &p.ProjectShiftID, &p.Tag, &p.Name, &p.Description, &p.RepoID, &p.ServerName, &p.PreParamsSchema, &p.OrderedSteps, &p.RollbackCmd, &reqInt); err != nil {
			return nil, err
		}
		p.RequiresApproval = reqInt != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteShiftPipeline(ctx context.Context, projectShiftID, idOrName string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shift_pipelines WHERE project_shift_id = ? AND (id = ? OR LOWER(name) = LOWER(?))`,
		projectShiftID, strings.TrimSpace(idOrName), strings.TrimSpace(idOrName))
	return err
}

// --- Task Nodes, Touched Files & Project Sessions -------------------------

func (s *Store) UpsertShiftTaskNode(ctx context.Context, n ShiftTaskNode) (ShiftTaskNode, error) {
	if strings.TrimSpace(n.ProjectShiftID) == "" || strings.TrimSpace(n.Title) == "" {
		return ShiftTaskNode{}, errors.New("shift: project_shift_id and task node title are required")
	}
	if n.ID == "" {
		n.ID = shiftRandomID("node")
	}
	if strings.TrimSpace(n.Status) == "" {
		n.Status = "PENDING"
	}
	n.UpdatedAt = time.Now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_task_nodes(id, project_shift_id, session_id, parent_id, step_order, title, status, driver_used, command_snippet, summary, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
		title = excluded.title, status = excluded.status,
		driver_used = CASE WHEN excluded.driver_used != '' THEN excluded.driver_used ELSE shift_task_nodes.driver_used END,
		command_snippet = CASE WHEN excluded.command_snippet != '' THEN excluded.command_snippet ELSE shift_task_nodes.command_snippet END,
		summary = CASE WHEN excluded.summary != '' THEN excluded.summary ELSE shift_task_nodes.summary END,
		step_order = CASE WHEN excluded.step_order > 0 THEN excluded.step_order ELSE shift_task_nodes.step_order END,
		updated_at = excluded.updated_at`,
		n.ID, n.ProjectShiftID, n.SessionID, n.ParentID, n.StepOrder, n.Title, strings.ToUpper(n.Status),
		n.DriverUsed, n.CommandSnippet, n.Summary, n.UpdatedAt.UnixMilli())
	return n, err
}

func (s *Store) ListShiftTaskNodes(ctx context.Context, projectShiftID, sessionID string, limit int) ([]ShiftTaskNode, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(sessionID) != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, session_id, parent_id, step_order, title, status, driver_used, command_snippet, summary, updated_at
			FROM shift_task_nodes WHERE project_shift_id = ? AND session_id = ? ORDER BY step_order ASC, updated_at ASC LIMIT ?`,
			projectShiftID, sessionID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, session_id, parent_id, step_order, title, status, driver_used, command_snippet, summary, updated_at
			FROM shift_task_nodes WHERE project_shift_id = ? ORDER BY updated_at DESC LIMIT ?`,
			projectShiftID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftTaskNode
	for rows.Next() {
		var n ShiftTaskNode
		var upd int64
		if err := rows.Scan(&n.ID, &n.ProjectShiftID, &n.SessionID, &n.ParentID, &n.StepOrder, &n.Title, &n.Status,
			&n.DriverUsed, &n.CommandSnippet, &n.Summary, &upd); err != nil {
			return nil, err
		}
		n.UpdatedAt = time.UnixMilli(upd)
		out = append(out, n)
	}
	return out, rows.Err()
}

// ListAllShiftTaskNodes returns legacy shift_task_nodes for projectShiftID (or all projects
// when empty) in chronological updated_at ASC, step_order ASC, id ASC order.
func (s *Store) ListAllShiftTaskNodes(ctx context.Context, projectShiftID string) ([]ShiftTaskNode, error) {
	query := `SELECT id, project_shift_id, session_id, parent_id, step_order, title, status, driver_used, command_snippet, summary, updated_at
		FROM shift_task_nodes`
	var args []any
	if strings.TrimSpace(projectShiftID) != "" {
		query += ` WHERE project_shift_id = ?`
		args = append(args, strings.TrimSpace(projectShiftID))
	}
	query += ` ORDER BY updated_at ASC, step_order ASC, id ASC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftTaskNode
	for rows.Next() {
		var n ShiftTaskNode
		var upd int64
		if err := rows.Scan(&n.ID, &n.ProjectShiftID, &n.SessionID, &n.ParentID, &n.StepOrder, &n.Title, &n.Status,
			&n.DriverUsed, &n.CommandSnippet, &n.Summary, &upd); err != nil {
			return nil, err
		}
		n.UpdatedAt = time.UnixMilli(upd)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) UpsertShiftTouchedFile(ctx context.Context, tf ShiftTouchedFile) error {
	if strings.TrimSpace(tf.ProjectShiftID) == "" || strings.TrimSpace(tf.FilePath) == "" {
		return nil
	}
	if tf.ID == "" {
		tf.ID = shiftRandomID("tf")
	}
	if tf.UpdatedAt.IsZero() {
		tf.UpdatedAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_touched_files(id, project_shift_id, session_id, file_path, change_type, git_diff_hash, summary, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, file_path) DO UPDATE SET
		project_shift_id = excluded.project_shift_id,
		change_type = excluded.change_type,
		git_diff_hash = excluded.git_diff_hash,
		summary = CASE WHEN excluded.summary != '' THEN excluded.summary ELSE shift_touched_files.summary END,
		updated_at = excluded.updated_at`,
		tf.ID, tf.ProjectShiftID, tf.SessionID, tf.FilePath, strings.ToUpper(tf.ChangeType), tf.GitDiffHash, tf.Summary, tf.UpdatedAt.UnixMilli())
	return err
}

func (s *Store) ListShiftTouchedFiles(ctx context.Context, projectShiftID, sessionID string, limit int) ([]ShiftTouchedFile, error) {
	if limit <= 0 {
		limit = 40
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(sessionID) != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, session_id, file_path, change_type, git_diff_hash, summary, updated_at
			FROM shift_touched_files WHERE project_shift_id = ? AND session_id = ? ORDER BY updated_at DESC LIMIT ?`,
			projectShiftID, sessionID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, session_id, file_path, change_type, git_diff_hash, summary, updated_at
			FROM shift_touched_files WHERE project_shift_id = ? ORDER BY updated_at DESC LIMIT ?`,
			projectShiftID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShiftTouchedFile
	for rows.Next() {
		var tf ShiftTouchedFile
		var upd int64
		if err := rows.Scan(&tf.ID, &tf.ProjectShiftID, &tf.SessionID, &tf.FilePath, &tf.ChangeType, &tf.GitDiffHash, &tf.Summary, &upd); err != nil {
			return nil, err
		}
		tf.UpdatedAt = time.UnixMilli(upd)
		out = append(out, tf)
	}
	return out, rows.Err()
}

func (s *Store) AddProjectRepo(ctx context.Context, r ProjectRepo) (ProjectRepo, error) {
	if strings.TrimSpace(r.ProjectShiftID) == "" || strings.TrimSpace(r.Path) == "" {
		return ProjectRepo{}, errors.New("shift: project_shift_id and repo path are required")
	}
	r.Path = filepath.Clean(strings.TrimSpace(r.Path))
	if strings.TrimSpace(r.Name) == "" {
		r.Name = filepath.Base(r.Path)
		if r.Name == "" || r.Name == "." || r.Name == "/" {
			r.Name = r.Path
		}
	} else {
		r.Name = strings.TrimSpace(r.Name)
	}
	r.Role = strings.TrimSpace(r.Role)
	if r.ID == "" {
		r.ID = shiftRandomID("repo")
	}
	if r.AddedAt.IsZero() {
		r.AddedAt = time.Now()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProjectRepo{}, err
	}
	defer tx.Rollback()

	var existingPrimary int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_repos WHERE project_shift_id = ? AND is_primary = 1`, r.ProjectShiftID).Scan(&existingPrimary); err != nil {
		return ProjectRepo{}, err
	}
	if existingPrimary == 0 {
		r.IsPrimary = true
	}
	if r.IsPrimary {
		if _, err := tx.ExecContext(ctx, `UPDATE project_repos SET is_primary = 0 WHERE project_shift_id = ?`, r.ProjectShiftID); err != nil {
			return ProjectRepo{}, err
		}
	}
	primInt := 0
	if r.IsPrimary {
		primInt = 1
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO project_repos(id, project_shift_id, path, name, role, is_primary, added_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
		project_shift_id = excluded.project_shift_id,
		name = CASE WHEN excluded.name != '' THEN excluded.name ELSE project_repos.name END,
		role = CASE WHEN excluded.role != '' THEN excluded.role ELSE project_repos.role END,
		is_primary = CASE WHEN excluded.is_primary = 1 THEN 1 ELSE project_repos.is_primary END`,
		r.ID, r.ProjectShiftID, r.Path, r.Name, r.Role, primInt, r.AddedAt.UnixMilli()); err != nil {
		return ProjectRepo{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO shift_bindings(id, project_shift_id, work_dir, last_used_at)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(work_dir) DO UPDATE SET project_shift_id = excluded.project_shift_id, last_used_at = excluded.last_used_at`,
		shiftRandomID("bind"), r.ProjectShiftID, r.Path, r.AddedAt.UnixMilli()); err != nil {
		return ProjectRepo{}, err
	}
	if err := tx.Commit(); err != nil {
		return ProjectRepo{}, err
	}
	saved, ok, err := s.GetProjectRepoByPath(ctx, r.Path)
	if err != nil {
		return ProjectRepo{}, err
	}
	if ok {
		return saved, nil
	}
	return r, nil
}

func (s *Store) RemoveProjectRepo(ctx context.Context, projectShiftID, repoID string) error {
	repo, ok, err := s.GetProjectRepo(ctx, repoID)
	if err != nil {
		return err
	}
	if !ok || repo.ProjectShiftID != projectShiftID {
		return sql.ErrNoRows
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_repos WHERE project_shift_id = ? AND id = ?`, projectShiftID, repoID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM shift_bindings WHERE project_shift_id = ? AND work_dir = ?`, projectShiftID, repo.Path); err != nil {
		return err
	}
	if repo.IsPrimary {
		var nextID string
		if qErr := tx.QueryRowContext(ctx, `SELECT id FROM project_repos WHERE project_shift_id = ? ORDER BY added_at ASC LIMIT 1`, projectShiftID).Scan(&nextID); qErr == nil && nextID != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE project_repos SET is_primary = 1 WHERE id = ?`, nextID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) SetPrimaryProjectRepo(ctx context.Context, projectShiftID, repoID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM project_repos WHERE project_shift_id = ? AND id = ?`, projectShiftID, repoID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.ExecContext(ctx, `UPDATE project_repos SET is_primary = 0 WHERE project_shift_id = ?`, projectShiftID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE project_repos SET is_primary = 1 WHERE project_shift_id = ? AND id = ?`, projectShiftID, repoID); err != nil {
		return err
	}
	return tx.Commit()
}

func scanProjectRepo(sc interface{ Scan(...any) error }) (ProjectRepo, bool, error) {
	var r ProjectRepo
	var primInt int
	var addedMs int64
	err := sc.Scan(&r.ID, &r.ProjectShiftID, &r.Path, &r.Name, &r.Role, &primInt, &addedMs)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectRepo{}, false, nil
	}
	if err != nil {
		return ProjectRepo{}, false, err
	}
	r.IsPrimary = primInt != 0
	r.AddedAt = time.UnixMilli(addedMs)
	return r, true, nil
}

func (s *Store) GetProjectRepo(ctx context.Context, repoID string) (ProjectRepo, bool, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, path, name, role, is_primary, added_at FROM project_repos WHERE id = ?`, strings.TrimSpace(repoID))
	return scanProjectRepo(row)
}

func (s *Store) GetProjectRepoByPath(ctx context.Context, workDir string) (ProjectRepo, bool, error) {
	clean := filepath.Clean(strings.TrimSpace(workDir))
	row := s.db.QueryRowContext(ctx, `SELECT id, project_shift_id, path, name, role, is_primary, added_at FROM project_repos WHERE path = ?`, clean)
	return scanProjectRepo(row)
}

func (s *Store) ListProjectRepos(ctx context.Context, projectShiftID string) ([]ProjectRepo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_shift_id, path, name, role, is_primary, added_at
		FROM project_repos WHERE project_shift_id = ? ORDER BY is_primary DESC, added_at ASC`, projectShiftID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectRepo
	for rows.Next() {
		r, ok, err := scanProjectRepo(rows)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

func (s *Store) ListAllProjectRepos(ctx context.Context) ([]ProjectRepo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, project_shift_id, path, name, role, is_primary, added_at
		FROM project_repos ORDER BY is_primary DESC, added_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectRepo
	for rows.Next() {
		r, ok, err := scanProjectRepo(rows)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

func (s *Store) AppendAgentWorkLog(ctx context.Context, l AgentWorkLog) (AgentWorkLog, error) {
	if strings.TrimSpace(l.ProjectShiftID) == "" || strings.TrimSpace(l.Summary) == "" {
		return AgentWorkLog{}, nil
	}
	if l.ID == "" {
		l.ID = shiftRandomID("wlog")
	}
	if strings.TrimSpace(l.EventType) == "" {
		l.EventType = "TURN_DONE"
	}
	if l.CreatedAt.IsZero() {
		l.CreatedAt = time.Now()
	}
	filesJSON := "[]"
	if len(l.FilesTouched) > 0 {
		if b, err := json.Marshal(l.FilesTouched); err == nil {
			filesJSON = string(b)
		}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_work_logs(id, project_shift_id, session_id, repo_id, repo_name, driver, event_type, summary, files_touched, detail, created_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.ProjectShiftID, l.SessionID, l.RepoID, l.RepoName, string(l.Driver), strings.ToUpper(l.EventType),
		l.Summary, filesJSON, l.Detail, l.CreatedAt.UnixMilli())
	return l, err
}

func (s *Store) ListShiftWorkLogs(ctx context.Context, projectShiftID, sessionID string, limit int) ([]AgentWorkLog, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(sessionID) != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, session_id, repo_id, repo_name, driver, event_type, summary, files_touched, detail, created_at
			FROM agent_work_logs WHERE project_shift_id = ? AND session_id = ? ORDER BY created_at DESC LIMIT ?`,
			projectShiftID, sessionID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT id, project_shift_id, session_id, repo_id, repo_name, driver, event_type, summary, files_touched, detail, created_at
			FROM agent_work_logs WHERE project_shift_id = ? ORDER BY created_at DESC LIMIT ?`,
			projectShiftID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentWorkLog
	for rows.Next() {
		var l AgentWorkLog
		var drv, filesJSON string
		var createdMs int64
		if err := rows.Scan(&l.ID, &l.ProjectShiftID, &l.SessionID, &l.RepoID, &l.RepoName, &drv, &l.EventType, &l.Summary, &filesJSON, &l.Detail, &createdMs); err != nil {
			return nil, err
		}
		l.Driver = drv
		l.CreatedAt = time.UnixMilli(createdMs)
		if strings.TrimSpace(filesJSON) != "" && filesJSON != "[]" {
			_ = json.Unmarshal([]byte(filesJSON), &l.FilesTouched)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// WorkLogsPage lists attribution logs in deterministic created_at DESC, id DESC
// keyset order using a limit+1 probe.
func (s *Store) WorkLogsPage(ctx context.Context, projectShiftID string, limit int, afterCreatedAt int64, afterID string) ([]AgentWorkLog, bool, error) {
	if limit <= 0 {
		limit = 30
	}
	query := `SELECT id, project_shift_id, session_id, repo_id, repo_name, driver, event_type, summary, files_touched, detail, created_at
		FROM agent_work_logs WHERE project_shift_id = ?`
	args := []any{projectShiftID}
	if afterID != "" {
		query += ` AND (created_at < ? OR (created_at = ? AND id < ?))`
		args = append(args, afterCreatedAt, afterCreatedAt, afterID)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []AgentWorkLog
	for rows.Next() {
		var l AgentWorkLog
		var drv, filesJSON string
		var createdMs int64
		if err := rows.Scan(&l.ID, &l.ProjectShiftID, &l.SessionID, &l.RepoID, &l.RepoName, &drv, &l.EventType, &l.Summary, &filesJSON, &l.Detail, &createdMs); err != nil {
			return nil, false, err
		}
		l.Driver = drv
		l.CreatedAt = time.UnixMilli(createdMs)
		if strings.TrimSpace(filesJSON) != "" && filesJSON != "[]" {
			_ = json.Unmarshal([]byte(filesJSON), &l.FilesTouched)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}
