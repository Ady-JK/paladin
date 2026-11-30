package sessionindex

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

func schemaFailureDatabase(t *testing.T, setup string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.fts.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.Exec(setup); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConnectSchemaFailureDoesNotPublishDatabase(t *testing.T) {
	for _, tc := range []struct{ name, setup string }{
		{"read-only docs", `CREATE VIEW docs AS SELECT 'fixture' AS text`},
		{"rejected version", `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TRIGGER reject_schema BEFORE INSERT ON meta BEGIN SELECT RAISE(FAIL, 'fixture rejects version'); END;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := schemaFailureDatabase(t, tc.setup)
			synctest.Test(t, func(t *testing.T) {
				idx := &Index{path: path}
				defer func() {
					if err := idx.Close(); err != nil {
						t.Error(err)
					}
					synctest.Wait()
				}()
				if err := idx.connect(); err == nil || !strings.HasPrefix(err.Error(), "io: session index ") {
					t.Fatalf("schema failure changed: %v", err)
				}
				if idx.db != nil {
					t.Error("failed schema setup published an open database")
				}
				// A failed acquisition must also release database/sql's opener
				// goroutine before this isolated bubble finishes.
			})
		})
	}
}

func TestOpenRepairsSchemaFailureAndReleasesBothAcquisitions(t *testing.T) {
	path := schemaFailureDatabase(t, `CREATE VIEW docs AS SELECT 'fixture' AS text`)
	synctest.Test(t, func(t *testing.T) {
		idx, err := Open(path)
		if err != nil {
			t.Fatalf("schema cache was not repaired: %v", err)
		}
		defer func() {
			if err := idx.Close(); err != nil {
				t.Error(err)
			}
			synctest.Wait()
		}()
		ctx := context.Background()
		if err := idx.ReplaceSession(ctx, "fixture", docs("fixture", "/w", "repairedindexword")); err != nil {
			t.Fatal(err)
		}
		hits, err := idx.Search(ctx, "repairedindexword", "/w", "", 5)
		if err != nil || len(hits) != 1 || hits[0].SessionID != "fixture" {
			t.Fatalf("repaired index was not usable: %+v, %v", hits, err)
		}
		// The bubble also detects the first pool's otherwise unreachable
		// opener goroutine after Open replaces a failed acquisition.
	})
}
