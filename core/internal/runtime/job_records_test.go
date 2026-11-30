package runtime

import (
	"path/filepath"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/tools"
)

func TestOrphanJobIDsAreScopedToTheirSessionDirectory(t *testing.T) {
	for _, scenario := range []struct {
		name           string
		sameDirectory  bool
		legacyOwner    bool
		aliasDirectory bool
		finalized      bool
		want           int
	}{
		{name: "another session with the same short job ID", want: 1},
		{name: "legacy record in another session", legacyOwner: true, want: 1},
		{name: "the current job", sameDirectory: true},
		{name: "legacy record for the current directory", sameDirectory: true, legacyOwner: true},
		{name: "equivalent directory spelling", sameDirectory: true, aliasDirectory: true},
		{name: "finalized record", finalized: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			liveDir, savedDir := t.TempDir(), t.TempDir()
			if scenario.sameDirectory {
				savedDir = liveDir
			}
			record := JobRecord{ID: "job-1", SessionID: "saved-session", Status: tools.JobRunning, Finalized: scenario.finalized, dir: savedDir}
			if scenario.sameDirectory {
				record.SessionID = "live-session"
			}
			if scenario.legacyOwner {
				record.SessionID = ""
			}
			if err := writeJobRecord(&record); err != nil {
				t.Fatal(err)
			}
			book := newJobBook(nil)
			book.live[record.ID] = &JobRecord{ID: record.ID, SessionID: "live-session", Status: tools.JobRunning, dir: liveDir}
			queryDir := savedDir
			if scenario.aliasDirectory {
				queryDir += string(filepath.Separator) + "."
			}
			orphans := book.orphans(queryDir)
			if len(orphans) != scenario.want {
				t.Fatalf("orphans = %+v, want %d records", orphans, scenario.want)
			}
			if len(orphans) == 1 && (orphans[0].ID != record.ID || orphans[0].dir != queryDir) {
				t.Fatalf("orphan identity or storage directory changed: %+v", orphans[0])
			}
		})
	}
}
