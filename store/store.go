// Package store persists Shift projects in a SQLite connection supplied by the host.
package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/hkdf"
)

// Store uses its host's SQLite connection. The host owns its lifetime and migrations.
type Store struct {
	db      *sql.DB
	credKey []byte
}

// New uses the existing database key to derive the separate Shift credential key.
func New(db *sql.DB, rawKey []byte) (*Store, error) {
	if db == nil {
		return nil, errors.New("store: a database connection is required")
	}
	if len(rawKey) != 32 {
		return nil, errors.New("store: a 32-byte database key is required")
	}
	credKey := make([]byte, 32)
	kdf := hkdf.New(sha256.New, rawKey, []byte("codaway-shift-cred-salt"), []byte("shift_credentials.v1"))
	if _, err := io.ReadFull(kdf, credKey); err != nil {
		return nil, fmt.Errorf("store: derive credential key: %w", err)
	}
	return &Store{db: db, credKey: credKey}, nil
}

// credentialSecretKey returns a defensive copy of the HKDF-derived 32-byte
// key used for field-level ChaCha20-Poly1305 encryption of Shift credentials.
func (s *Store) credentialSecretKey() ([]byte, error) {
	if s == nil || len(s.credKey) != 32 {
		return nil, errors.New("store: credential secret key unavailable")
	}
	out := make([]byte, 32)
	copy(out, s.credKey)
	return out, nil
}
