package store

import (
	"context"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"
)

func TestV11ProjectAndCredentialSurviveV12Migration(t *testing.T) {
	db, err := driver.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		t.Fatal(err)
	}
	st, err := New(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}

	const (
		projectID = "shf_legacy"
		envID     = "env_legacy"
		tag       = "test"
		keyName   = "EXAMPLE_TOKEN"
		value     = "legacy-test-fixture"
	)
	encrypted, err := encryptCredentialValue(st.credKey, projectID, envID, keyName, value)
	if err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := MigrateV11(tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO shift_projects(project_shift_id,name,created_at,updated_at) VALUES(?,?,1,1)`, projectID, "legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO shift_bindings(id,project_shift_id,work_dir,last_used_at) VALUES('binding',?,?,1)`, projectID, workdir); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO shift_environments(id,project_shift_id,name) VALUES(?,?,?)`, envID, projectID, tag); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO shift_credentials(id,project_shift_id,env_id,key_name,encrypted_value,updated_at) VALUES('credential',?,?,?,?,1)`, projectID, envID, keyName, encrypted); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateV12(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	repo, found, err := st.GetProjectRepoByPath(ctx, workdir)
	if err != nil || !found || !repo.IsPrimary || repo.ProjectShiftID != projectID {
		t.Fatalf("legacy binding was not migrated to the primary repo: %+v, found=%v, err=%v", repo, found, err)
	}
	creds, err := st.DecryptShiftCredentialsByTag(ctx, projectID, tag)
	if err != nil || creds[keyName] != value {
		t.Fatalf("legacy credential did not survive migration: %v", err)
	}
	meta, err := st.ListShiftCredentialsMeta(ctx, projectID, tag)
	if err != nil || len(meta) != 1 || meta[0].MaskedPreview != MaskSecretPreview(value) {
		t.Fatalf("legacy credential preview did not migrate: %v", err)
	}
}
