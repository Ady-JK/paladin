package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/snapshot"
)

func countsRepo(t *testing.T) (*snapshot.Repo, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	cwd := t.TempDir()
	repo, err := snapshot.NewStore(t.TempDir()).Repo(cwd)
	if err != nil || repo == nil {
		t.Fatalf("repo: %v %v", repo, err)
	}
	return repo, cwd
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFilesCountTheNetChangeOverEveryTurnThatTouchedAFile(t *testing.T) {
	repo, cwd := countsRepo(t)
	ctx := context.Background()
	r := &AgentRuntime{}

	writeFile(t, cwd, "multi.txt", "a\nb\nc\n")
	writeFile(t, cwd, "once.txt", "x\n")
	t0, err := repo.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Turn 1 rewrites multi.txt's middle line; turn 2 changes it back and adds a line.
	writeFile(t, cwd, "multi.txt", "a\nB\nc\n")
	writeFile(t, cwd, "once.txt", "x\ny\nz\n")
	t1, err := repo.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, cwd, "multi.txt", "a\nb\nc\nd\n")
	t2, err := repo.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}

	d1, err := r.compare(ctx, repo, t0, t1)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := r.compare(ctx, repo, t1, t2)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]fileSpan{}
	for _, d := range d1 {
		all[d.Path] = fileSpan{state: fileState{first: d.Before, last: d.After}, from: t0, to: t1}
	}
	for _, d := range d2 {
		span := fileSpan{state: fileState{first: d.Before, last: d.After}, from: t1, to: t2}
		if previous, ok := all[d.Path]; ok {
			span.state.first, span.from = previous.state.first, previous.from
		}
		all[d.Path] = span
	}

	files := r.sessionFiles(ctx, repo, all)
	got := map[string]ChangedFile{}
	for _, f := range files {
		got[f.Path] = f
	}
	// once.txt was touched by one turn: +2 -0.
	if f := got["once.txt"]; f.Added == nil || *f.Added != 2 || *f.Removed != 0 {
		t.Fatalf("once.txt = %+v", f)
	}
	// multi.txt went a,b,c -> a,B,c -> a,b,c,d: net one line added, none removed
	// (summing the turns would say +3 -1).
	if f := got["multi.txt"]; f.Added == nil || *f.Added != 1 || *f.Removed != 0 || f.Status != "modified" {
		t.Fatalf("multi.txt = %+v", f)
	}
}

func TestACachedComparisonIsReusedAndTheCacheStaysBounded(t *testing.T) {
	repo, cwd := countsRepo(t)
	ctx := context.Background()
	r := &AgentRuntime{}
	writeFile(t, cwd, "f.txt", "1\n")
	a, err := repo.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, cwd, "f.txt", "1\n2\n")
	b, err := repo.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, err := r.compare(ctx, repo, a, b)
	if err != nil || len(first) != 1 {
		t.Fatalf("compare: %v %v", first, err)
	}
	// The second answer comes from memory: it is the very same slice, and it
	// survives the repo's trees being unreachable.
	second, err := r.compare(ctx, repo, a, b)
	if err != nil || &first[0] != &second[0] {
		t.Fatalf("not cached: %v", err)
	}
	for i := 0; i < compareCacheSize+5; i++ {
		r.compares.store("k"+string(rune('a'+i%26))+string(rune('a'+i/26)), nil)
	}
	r.compares.mu.Lock()
	size := len(r.compares.m)
	r.compares.mu.Unlock()
	if size > compareCacheSize {
		t.Fatalf("cache grew to %d", size)
	}
}
