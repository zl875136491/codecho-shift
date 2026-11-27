package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const workSchema = `
CREATE TABLE IF NOT EXISTS shift_work_items (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES shift_projects(project_shift_id) ON DELETE CASCADE,
    repo_id TEXT NOT NULL,
    repo_family TEXT NOT NULL,
    title TEXT NOT NULL,
    objective TEXT NOT NULL,
    status TEXT NOT NULL CHECK(status IN ('open','closed')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS shift_work_items_project
    ON shift_work_items(project_id, status, updated_at DESC, id);

CREATE TABLE IF NOT EXISTS shift_handoffs (
    id TEXT PRIMARY KEY,
    work_item_id TEXT NOT NULL REFERENCES shift_work_items(id) ON DELETE CASCADE,
    previous_id TEXT NOT NULL,
    payload TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS shift_handoffs_work_item
    ON shift_handoffs(work_item_id, created_at DESC, id);
`

// EnsureWorkItems adds the project work tables without changing the host's
// schema version. Older hosts can continue to use the same database.
func (s *Store) EnsureWorkItems(ctx context.Context) error {
	var count int
	err := s.db.QueryRowContext(ctx, `
        SELECT count(*) FROM sqlite_master
        WHERE (type='table' AND name IN ('shift_work_items','shift_handoffs'))
           OR (type='index' AND name IN ('shift_work_items_project','shift_handoffs_work_item'))
    `).Scan(&count)
	if err != nil || count == 4 {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, workSchema); err != nil {
		return err
	}
	return tx.Commit()
}

type WorkItem struct {
	ID         string    `json:"id"`
	ProjectID  string    `json:"project_id"`
	RepoID     string    `json:"repo_id,omitempty"`
	RepoFamily string    `json:"-"`
	Title      string    `json:"title"`
	Objective  string    `json:"objective,omitempty"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type WorkVerification struct {
	Command string `json:"command"`
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
}

type HandoffFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Digest string `json:"digest,omitempty"`
	Index  string `json:"index,omitempty"`
}

type CheckoutSnapshot struct {
	Root         string        `json:"worktree"`
	RepoID       string        `json:"repo_id,omitempty"`
	Family       string        `json:"repo_family,omitempty"`
	Branch       string        `json:"branch,omitempty"`
	Head         string        `json:"head,omitempty"`
	Files        []HandoffFile `json:"files,omitempty"`
	FilesOmitted bool          `json:"files_omitted,omitempty"`
}

type Handoff struct {
	ID           string             `json:"id"`
	WorkItemID   string             `json:"work_item_id"`
	PreviousID   string             `json:"previous_id,omitempty"`
	Author       string             `json:"author,omitempty"`
	SessionID    string             `json:"session_id,omitempty"`
	Summary      string             `json:"summary"`
	Completed    []string           `json:"completed,omitempty"`
	Notes        []string           `json:"notes,omitempty"`
	NextSteps    []string           `json:"next_steps,omitempty"`
	Blockers     []string           `json:"blockers,omitempty"`
	Evidence     []string           `json:"evidence,omitempty"`
	Verification []WorkVerification `json:"verification,omitempty"`
	Checkout     CheckoutSnapshot   `json:"checkout"`
	PublishedAt  time.Time          `json:"published_at"`
}

const workColumns = "id, project_id, repo_id, repo_family, title, objective, status, created_at, updated_at"

func scanWorkItem(row interface{ Scan(...any) error }) (WorkItem, error) {
	var w WorkItem
	var created, updated int64
	err := row.Scan(&w.ID, &w.ProjectID, &w.RepoID, &w.RepoFamily, &w.Title, &w.Objective, &w.Status, &created, &updated)
	w.CreatedAt, w.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	return w, err
}

func (s *Store) CreateWorkItem(ctx context.Context, w WorkItem) (WorkItem, error) {
	w.ID, w.Status = shiftRandomID("work"), "open"
	w.CreatedAt = time.Now().UTC().Truncate(time.Millisecond)
	w.UpdatedAt = w.CreatedAt
	_, err := s.db.ExecContext(ctx, `INSERT INTO shift_work_items (`+workColumns+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		w.ID, w.ProjectID, w.RepoID, w.RepoFamily, w.Title, w.Objective, w.Status, w.CreatedAt.UnixMilli(), w.UpdatedAt.UnixMilli())
	return w, err
}

func (s *Store) WorkItem(ctx context.Context, projectID, id string) (WorkItem, error) {
	w, err := scanWorkItem(s.db.QueryRowContext(ctx, `SELECT `+workColumns+` FROM shift_work_items WHERE project_id=? AND id=?`, projectID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return w, errors.New("work item not found in this project")
	}
	return w, err
}

func (s *Store) ListWorkItems(ctx context.Context, projectID string, openOnly bool, limit int) ([]WorkItem, error) {
	query := `SELECT ` + workColumns + ` FROM shift_work_items WHERE project_id=?`
	if openOnly {
		query += ` AND status='open'`
	}
	query += ` ORDER BY updated_at DESC, id LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []WorkItem
	for rows.Next() {
		w, err := scanWorkItem(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, w)
	}
	return result, rows.Err()
}

// WorkCandidates selects work in this repository family before applying the limit.
func (s *Store) WorkCandidates(ctx context.Context, projectID, repoID, family string, limit int) ([]WorkItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workColumns+` FROM shift_work_items
		WHERE project_id=? AND status='open'
		  AND ((repo_id<>'' AND repo_id=?) OR (repo_family<>'' AND repo_family=?))
		ORDER BY updated_at DESC, id LIMIT ?`, projectID, repoID, family, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []WorkItem
	for rows.Next() {
		w, err := scanWorkItem(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, w)
	}
	return result, rows.Err()
}

func (s *Store) CloseWorkItem(ctx context.Context, projectID, id string) (WorkItem, error) {
	w, err := scanWorkItem(s.db.QueryRowContext(ctx, `UPDATE shift_work_items SET status='closed', updated_at=?
		WHERE project_id=? AND id=? RETURNING `+workColumns, time.Now().UnixMilli(), projectID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return w, errors.New("work item not found in this project")
	}
	return w, err
}

func scanHandoff(row interface{ Scan(...any) error }) (Handoff, error) {
	var payload []byte
	var h Handoff
	if err := row.Scan(&payload); err != nil {
		return h, err
	}
	err := json.Unmarshal(payload, &h)
	return h, err
}

func (s *Store) Handoff(ctx context.Context, projectID, id string) (Handoff, error) {
	h, err := scanHandoff(s.db.QueryRowContext(ctx, `SELECT h.payload FROM shift_handoffs h
		JOIN shift_work_items w ON w.id=h.work_item_id WHERE w.project_id=? AND h.id=?`, projectID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return h, errors.New("handoff not found in this project")
	}
	return h, err
}

func (s *Store) LatestHandoff(ctx context.Context, projectID, workID string) (Handoff, error) {
	h, err := scanHandoff(s.db.QueryRowContext(ctx, `SELECT h.payload FROM shift_handoffs h
		JOIN shift_work_items w ON w.id=h.work_item_id WHERE w.project_id=? AND w.id=?
		ORDER BY h.rowid DESC LIMIT 1`, projectID, workID))
	if errors.Is(err, sql.ErrNoRows) {
		return h, nil
	}
	return h, err
}

func (s *Store) ListHandoffs(ctx context.Context, projectID string, limit int) ([]Handoff, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT h.payload FROM shift_handoffs h
		JOIN shift_work_items w ON w.id=h.work_item_id WHERE w.project_id=? ORDER BY h.rowid DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []Handoff
	for rows.Next() {
		h, err := scanHandoff(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, h)
	}
	return entries, rows.Err()
}

// PublishHandoff appends a snapshot only if its predecessor is still current.
// The first write takes a SQLite write lock before any predecessor is read.
func (s *Store) PublishHandoff(ctx context.Context, projectID string, h Handoff) (Handoff, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Handoff{}, err
	}
	defer tx.Rollback()
	h.ID, h.PublishedAt = shiftRandomID("ho"), time.Now().UTC().Truncate(time.Millisecond)
	res, err := tx.ExecContext(ctx, `UPDATE shift_work_items SET updated_at=? WHERE id=? AND project_id=? AND status='open'`,
		h.PublishedAt.UnixMilli(), h.WorkItemID, projectID)
	if err != nil {
		return Handoff{}, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return Handoff{}, err
	} else if n == 0 {
		return Handoff{}, errors.New("open work item not found in this project")
	}
	var latest string
	err = tx.QueryRowContext(ctx, `SELECT id FROM shift_handoffs WHERE work_item_id=? ORDER BY rowid DESC LIMIT 1`, h.WorkItemID).Scan(&latest)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Handoff{}, err
	}
	if h.PreviousID != latest {
		return Handoff{}, errors.New("handoff changed: read the latest handoff before publishing its successor")
	}
	payload, err := json.Marshal(h)
	if err != nil {
		return Handoff{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO shift_handoffs(id,work_item_id,previous_id,payload,created_at) VALUES (?,?,?,?,?)`,
		h.ID, h.WorkItemID, h.PreviousID, payload, h.PublishedAt.UnixMilli()); err != nil {
		return Handoff{}, err
	}
	if err := tx.Commit(); err != nil {
		return Handoff{}, err
	}
	return h, nil
}

// WorkItemsPage lists work items for projectID in deterministic created_at DESC, id DESC
// keyset order using a limit+1 probe.
func (s *Store) WorkItemsPage(ctx context.Context, projectID, status string, limit int, afterCreatedAt int64, afterID string) ([]WorkItem, bool, error) {
	if limit <= 0 {
		limit = 30
	}
	query := `SELECT ` + workColumns + ` FROM shift_work_items WHERE project_id=?`
	args := []any{projectID}
	if status != "" {
		query += ` AND status=?`
		args = append(args, status)
	}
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
	var result []WorkItem
	for rows.Next() {
		w, err := scanWorkItem(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, w)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(result) > limit
	if hasMore {
		result = result[:limit]
	}
	return result, hasMore, nil
}

// HandoffsPage lists handoffs for one work item within projectID in deterministic
// created_at DESC, id DESC keyset order using a limit+1 probe.
func (s *Store) HandoffsPage(ctx context.Context, projectID, workItemID string, limit int, afterPublishedAt int64, afterID string) ([]Handoff, bool, error) {
	if limit <= 0 {
		limit = 30
	}
	query := `SELECT h.payload FROM shift_handoffs h
		JOIN shift_work_items w ON w.id=h.work_item_id
		WHERE w.project_id=? AND w.id=?`
	args := []any{projectID, workItemID}
	if afterID != "" {
		query += ` AND (h.created_at < ? OR (h.created_at = ? AND h.id < ?))`
		args = append(args, afterPublishedAt, afterPublishedAt, afterID)
	}
	query += ` ORDER BY h.created_at DESC, h.id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var result []Handoff
	for rows.Next() {
		h, err := scanHandoff(rows)
		if err != nil {
			return nil, false, err
		}
		result = append(result, h)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(result) > limit
	if hasMore {
		result = result[:limit]
	}
	return result, hasMore, nil
}

// InsertMigratedWorkItemAndHandoff idempotently writes a converted legacy work item
// and its initial handoff snapshot while preserving original timestamps.
func (s *Store) InsertMigratedWorkItemAndHandoff(ctx context.Context, w WorkItem, h Handoff) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM shift_work_items WHERE id=?`, w.ID).Scan(&exists); err != nil {
		return false, err
	}
	if exists > 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO shift_work_items (`+workColumns+`) VALUES (?,?,?,?,?,?,?,?,?)`,
		w.ID, w.ProjectID, w.RepoID, w.RepoFamily, w.Title, w.Objective, w.Status,
		w.CreatedAt.UTC().UnixMilli(), w.UpdatedAt.UTC().UnixMilli()); err != nil {
		return false, err
	}
	payload, err := json.Marshal(h)
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO shift_handoffs(id,work_item_id,previous_id,payload,created_at) VALUES (?,?,?,?,?)`,
		h.ID, w.ID, h.PreviousID, payload, h.PublishedAt.UTC().UnixMilli()); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
