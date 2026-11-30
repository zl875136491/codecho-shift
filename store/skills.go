package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const shiftSkillsSchema = `
CREATE TABLE IF NOT EXISTS shift_skills (
	id               TEXT PRIMARY KEY,
	project_shift_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
	tag              TEXT NOT NULL DEFAULT '',
	name             TEXT NOT NULL COLLATE NOCASE,
	description      TEXT NOT NULL DEFAULT '',
	content          TEXT NOT NULL DEFAULT '',
	trigger_pattern  TEXT NOT NULL DEFAULT '',
	tags_json        TEXT NOT NULL DEFAULT '[]',
	source           TEXT NOT NULL DEFAULT '',
	is_active        INTEGER NOT NULL DEFAULT 1,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL,
	UNIQUE(project_shift_id, name)
);
CREATE INDEX IF NOT EXISTS idx_shift_skills_project
	ON shift_skills(project_shift_id, updated_at DESC, id);
`

// ShiftSkill stores reusable project-level instructions/workflows synced via Shift.
type ShiftSkill struct {
	ID             string    `json:"id"`
	ProjectShiftID string    `json:"project_shift_id"`
	Tag            string    `json:"tag,omitempty"`
	Name           string    `json:"name"`
	Description    string    `json:"description,omitempty"`
	Content        string    `json:"content,omitempty"`
	TriggerPattern string    `json:"trigger_pattern,omitempty"`
	Tags           []string  `json:"tags,omitempty"`
	Source         string    `json:"source,omitempty"`
	IsActive       bool      `json:"active"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ShiftSkillQuery filters Shift skills for UI browsing, MCP lookup, or CLI output.
type ShiftSkillQuery struct {
	Tag        string
	Status     string // "" | "active" | "inactive"
	Query      string
	ActiveOnly bool
}

// EnsureSkills adds the shift_skills table and index idempotently without
// altering the host database's schema version.
func (s *Store) EnsureSkills(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("shift: store unavailable")
	}
	_, err := s.db.ExecContext(ctx, shiftSkillsSchema)
	return err
}

func ensureSkillsTx(tx *sql.Tx) error {
	_, err := tx.Exec(shiftSkillsSchema)
	return err
}

func normalizeSkillTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

const shiftSkillColumns = `id, project_shift_id, tag, name, description, content, trigger_pattern, tags_json, source, is_active, created_at, updated_at`

func scanShiftSkill(scan func(dest ...any) error) (ShiftSkill, error) {
	var sk ShiftSkill
	var tagsJSON string
	var activeInt int
	var createdMs, updatedMs int64
	if err := scan(
		&sk.ID,
		&sk.ProjectShiftID,
		&sk.Tag,
		&sk.Name,
		&sk.Description,
		&sk.Content,
		&sk.TriggerPattern,
		&tagsJSON,
		&sk.Source,
		&activeInt,
		&createdMs,
		&updatedMs,
	); err != nil {
		return ShiftSkill{}, err
	}
	sk.IsActive = activeInt != 0
	sk.CreatedAt = time.UnixMilli(createdMs)
	sk.UpdatedAt = time.UnixMilli(updatedMs)
	if strings.TrimSpace(tagsJSON) != "" {
		var parsed []string
		if err := json.Unmarshal([]byte(tagsJSON), &parsed); err == nil {
			sk.Tags = normalizeSkillTags(parsed)
		}
	}
	return sk, nil
}

// UpsertShiftSkill creates or updates a project Skill. When id is omitted, an
// existing Skill in the same project with a case-insensitively matching name
// is updated in place.
func (s *Store) UpsertShiftSkill(ctx context.Context, sk ShiftSkill) (ShiftSkill, error) {
	if err := s.EnsureSkills(ctx); err != nil {
		return ShiftSkill{}, err
	}
	sk.ProjectShiftID = strings.TrimSpace(sk.ProjectShiftID)
	sk.Tag = strings.TrimSpace(sk.Tag)
	sk.Name = strings.TrimSpace(sk.Name)
	sk.Description = strings.TrimSpace(sk.Description)
	sk.Content = strings.TrimSpace(sk.Content)
	sk.TriggerPattern = strings.TrimSpace(sk.TriggerPattern)
	sk.Source = strings.TrimSpace(sk.Source)
	sk.Tags = normalizeSkillTags(sk.Tags)

	if sk.ProjectShiftID == "" || sk.Name == "" {
		return ShiftSkill{}, errors.New("shift: project_shift_id and skill name are required")
	}

	now := time.Now()
	sk.UpdatedAt = now
	tagsRaw, _ := json.Marshal(sk.Tags)
	if len(tagsRaw) == 0 {
		tagsRaw = []byte("[]")
	}
	activeInt := 0
	if sk.IsActive {
		activeInt = 1
	}

	if sk.ID != "" {
		existing, found, err := s.GetShiftSkillByID(ctx, sk.ProjectShiftID, sk.ID)
		if err != nil {
			return ShiftSkill{}, err
		}
		if found {
			var conflictID string
			err := s.db.QueryRowContext(ctx,
				`SELECT id FROM shift_skills WHERE project_shift_id = ? AND name = ? AND id != ?`,
				sk.ProjectShiftID, sk.Name, sk.ID,
			).Scan(&conflictID)
			if err == nil && conflictID != "" {
				return ShiftSkill{}, fmt.Errorf("shift: skill %q already exists in project", sk.Name)
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return ShiftSkill{}, err
			}
			if sk.Source == "" {
				sk.Source = existing.Source
			}
			if sk.CreatedAt.IsZero() {
				sk.CreatedAt = existing.CreatedAt
			}
			if _, err := s.db.ExecContext(ctx,
				`UPDATE shift_skills
				 SET tag = ?, name = ?, description = ?, content = ?, trigger_pattern = ?, tags_json = ?, source = ?, is_active = ?, updated_at = ?
				 WHERE project_shift_id = ? AND id = ?`,
				sk.Tag, sk.Name, sk.Description, sk.Content, sk.TriggerPattern, string(tagsRaw), sk.Source, activeInt, sk.UpdatedAt.UnixMilli(),
				sk.ProjectShiftID, sk.ID,
			); err != nil {
				return ShiftSkill{}, err
			}
			return sk, nil
		}
	}

	existingByName, foundByName, err := s.getShiftSkillByName(ctx, sk.ProjectShiftID, sk.Name)
	if err != nil {
		return ShiftSkill{}, err
	}
	if foundByName {
		if sk.ID == "" {
			sk.ID = existingByName.ID
		}
		if sk.Source == "" {
			sk.Source = existingByName.Source
		}
		sk.CreatedAt = existingByName.CreatedAt
		if _, err := s.db.ExecContext(ctx,
			`UPDATE shift_skills
			 SET tag = ?, name = ?, description = ?, content = ?, trigger_pattern = ?, tags_json = ?, source = ?, is_active = ?, updated_at = ?
			 WHERE project_shift_id = ? AND id = ?`,
			sk.Tag, sk.Name, sk.Description, sk.Content, sk.TriggerPattern, string(tagsRaw), sk.Source, activeInt, sk.UpdatedAt.UnixMilli(),
			sk.ProjectShiftID, existingByName.ID,
		); err != nil {
			return ShiftSkill{}, err
		}
		sk.ID = existingByName.ID
		return sk, nil
	}

	if sk.ID == "" {
		sk.ID = shiftRandomID("skl")
	}
	if sk.CreatedAt.IsZero() {
		sk.CreatedAt = now
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO shift_skills(id, project_shift_id, tag, name, description, content, trigger_pattern, tags_json, source, is_active, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sk.ID, sk.ProjectShiftID, sk.Tag, sk.Name, sk.Description, sk.Content, sk.TriggerPattern, string(tagsRaw), sk.Source, activeInt,
		sk.CreatedAt.UnixMilli(), sk.UpdatedAt.UnixMilli(),
	); err != nil {
		return ShiftSkill{}, err
	}
	return sk, nil
}

func (s *Store) getShiftSkillByName(ctx context.Context, projectShiftID, name string) (ShiftSkill, bool, error) {
	if err := s.EnsureSkills(ctx); err != nil {
		return ShiftSkill{}, false, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT `+shiftSkillColumns+` FROM shift_skills WHERE project_shift_id = ? AND name = ?`,
		strings.TrimSpace(projectShiftID), strings.TrimSpace(name),
	)
	sk, err := scanShiftSkill(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftSkill{}, false, nil
	}
	if err != nil {
		return ShiftSkill{}, false, err
	}
	return sk, true, nil
}

// GetShiftSkillByID returns a single Skill strictly by its ID within projectShiftID.
func (s *Store) GetShiftSkillByID(ctx context.Context, projectShiftID, skillID string) (ShiftSkill, bool, error) {
	if err := s.EnsureSkills(ctx); err != nil {
		return ShiftSkill{}, false, err
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT `+shiftSkillColumns+` FROM shift_skills WHERE project_shift_id = ? AND id = ?`,
		strings.TrimSpace(projectShiftID), strings.TrimSpace(skillID),
	)
	sk, err := scanShiftSkill(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ShiftSkill{}, false, nil
	}
	if err != nil {
		return ShiftSkill{}, false, err
	}
	return sk, true, nil
}

// GetShiftSkill finds a single Skill by exact ID or case-insensitive name.
func (s *Store) GetShiftSkill(ctx context.Context, projectShiftID, idOrName string) (ShiftSkill, bool, error) {
	clean := strings.TrimSpace(idOrName)
	if clean == "" {
		return ShiftSkill{}, false, nil
	}
	if sk, found, err := s.GetShiftSkillByID(ctx, projectShiftID, clean); err != nil || found {
		return sk, found, err
	}
	return s.getShiftSkillByName(ctx, projectShiftID, clean)
}

// ListShiftSkills lists all Skills for a project ordered by updated_at DESC, id DESC.
func (s *Store) ListShiftSkills(ctx context.Context, projectShiftID, tagFilter string, activeOnly bool) ([]ShiftSkill, error) {
	return s.QueryShiftSkills(ctx, projectShiftID, ShiftSkillQuery{
		Tag:        tagFilter,
		ActiveOnly: activeOnly,
	})
}

// QueryShiftSkills filters a project's Skills by tag, active status, and free-text query.
func (s *Store) QueryShiftSkills(ctx context.Context, projectShiftID string, filter ShiftSkillQuery) ([]ShiftSkill, error) {
	if err := s.EnsureSkills(ctx); err != nil {
		return nil, err
	}
	q := `SELECT ` + shiftSkillColumns + ` FROM shift_skills WHERE project_shift_id = ?`
	args := []any{strings.TrimSpace(projectShiftID)}

	status := strings.ToLower(strings.TrimSpace(filter.Status))
	if filter.ActiveOnly || status == "active" {
		q += ` AND is_active = 1`
	} else if status == "inactive" {
		q += ` AND is_active = 0`
	}
	q += ` ORDER BY updated_at DESC, id DESC`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cleanTag := strings.TrimSpace(filter.Tag)
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(filter.Query)))

	var out []ShiftSkill
	for rows.Next() {
		sk, err := scanShiftSkill(rows.Scan)
		if err != nil {
			return nil, err
		}
		if cleanTag != "" && !skillMatchesTag(sk, cleanTag) {
			continue
		}
		if len(tokens) > 0 && !skillMatchesTokens(sk, tokens) {
			continue
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

func skillMatchesTag(sk ShiftSkill, tag string) bool {
	if strings.EqualFold(sk.Tag, tag) {
		return true
	}
	for _, t := range sk.Tags {
		if strings.EqualFold(t, tag) {
			return true
		}
	}
	return false
}

func skillMatchesTokens(sk ShiftSkill, tokens []string) bool {
	haystack := strings.ToLower(strings.Join([]string{
		sk.Name,
		sk.Description,
		sk.Content,
		sk.TriggerPattern,
		sk.Tag,
		strings.Join(sk.Tags, " "),
		sk.Source,
	}, "\n"))
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

// SetShiftSkillActive enables or disables a Skill matched by ID or name.
func (s *Store) SetShiftSkillActive(ctx context.Context, projectShiftID, idOrName string, active bool) (ShiftSkill, error) {
	if err := s.EnsureSkills(ctx); err != nil {
		return ShiftSkill{}, err
	}
	sk, found, err := s.GetShiftSkill(ctx, projectShiftID, idOrName)
	if err != nil {
		return ShiftSkill{}, err
	}
	if !found {
		return ShiftSkill{}, sql.ErrNoRows
	}
	activeInt := 0
	if active {
		activeInt = 1
	}
	now := time.Now()
	if _, err := s.db.ExecContext(ctx,
		`UPDATE shift_skills SET is_active = ?, updated_at = ? WHERE project_shift_id = ? AND id = ?`,
		activeInt, now.UnixMilli(), strings.TrimSpace(projectShiftID), sk.ID,
	); err != nil {
		return ShiftSkill{}, err
	}
	sk.IsActive = active
	sk.UpdatedAt = now
	return sk, nil
}

// DeleteShiftSkill deletes a Skill matched by ID or case-insensitive name.
func (s *Store) DeleteShiftSkill(ctx context.Context, projectShiftID, idOrName string) error {
	if err := s.EnsureSkills(ctx); err != nil {
		return err
	}
	clean := strings.TrimSpace(idOrName)
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM shift_skills WHERE project_shift_id = ? AND (id = ? OR name = ?)`,
		strings.TrimSpace(projectShiftID), clean, clean,
	)
	return err
}
