package api

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/maxjb-xyz/reverb/internal/store"
)

// migratedDB is the bytes of an empty, fully migrated database, made once.
// Migrating takes over a second under the race detector, and hundreds of tests
// here each want a database.
var migratedDB = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "reverb-api-test-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "t.db")
	st, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	if err := st.Migrate(); err != nil {
		_ = st.Close()
		return nil, err
	}
	// A clean close folds the write-ahead log into the file.
	if err := st.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// openStore opens a new database at path that is already migrated, so the
// caller's Migrate has nothing left to do.
func openStore(path string) (*store.Store, error) {
	b, err := migratedDB()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return nil, err
	}
	return store.Open(path)
}
