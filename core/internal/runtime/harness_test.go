package runtime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/claude"
	"github.com/Ady-JK/paladin/core/internal/codex"
)

func TestHarnessSessionCreationPreservesAgentAndWorkspace(t *testing.T) {
	// Creation only locates the executable. Pointing both agents at Go also
	// checks that opening a session needs no agent handshake or model call.
	bin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(codex.BinEnv, bin)
	t.Setenv(claude.BinEnv, bin)
	for _, name := range []string{HarnessCodex, HarnessClaude} {
		for _, worktree := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/worktree=%v", name, worktree), func(t *testing.T) {
				repo := gitRepo(t)
				cwd := filepath.Join(repo, "sub")
				rt, _ := testRuntime(t)
				t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
				opened, err := rt.OpenSessionWith("", cwd, OpenOpts{Harness: name, Model: " fake-model ", Worktree: worktree, Name: "boundary"})
				if err != nil {
					t.Fatal(err)
				}
				if opened.SessionID == "" || opened.Provider != name || opened.Harness != name || opened.Model != "fake-model" {
					t.Fatalf("external session identity changed: %+v", opened)
				}
				if worktree {
					wt := opened.Worktree
					if wt == nil || wt.Branch != "paladin/boundary" || wt.BaseBranch != "main" || wt.Origin != cwd || opened.Cwd != filepath.Join(wt.Path, "sub") {
						t.Fatalf("external worktree view changed: session=%+v worktree=%+v", opened, wt)
					}
				} else if opened.Worktree != nil || opened.Cwd != cwd {
					t.Fatalf("plain external session changed workspace: %+v", opened)
				}
				stored, err := rt.transcripts.Load(opened.Cwd, opened.SessionID)
				if err != nil {
					t.Fatal(err)
				}
				meta := stored.Meta
				if meta.Harness == nil || meta.Harness.Name != name || meta.Harness.ThreadID != "" || derefString(meta.Provider) != name || derefString(meta.Model) != "fake-model" || meta.Cwd != opened.Cwd {
					t.Fatalf("external session metadata changed: %+v", meta)
				}
				if worktree {
					if meta.Worktree == nil || meta.Worktree.Path != opened.Worktree.Path || meta.Worktree.Origin != cwd || meta.Worktree.Branch != opened.Worktree.Branch {
						t.Fatalf("external worktree was not persisted: %+v", meta.Worktree)
					}
				} else if meta.Worktree != nil {
					t.Fatalf("plain session persisted a worktree: %+v", meta.Worktree)
				}
				infos, err := rt.ListSessions("", 0)
				if err != nil || len(infos) != 1 || infos[0].SessionID != opened.SessionID || infos[0].Harness != name {
					t.Fatalf("external session did not reach the catalog: %+v, %v", infos, err)
				}
			})
		}
	}
}

func TestHarnessSessionUnavailableAgentLeavesNoSession(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-agent")
	t.Setenv(codex.BinEnv, missing)
	t.Setenv(claude.BinEnv, missing)
	for _, name := range []string{HarnessCodex, HarnessClaude, "unregistered"} {
		for _, worktree := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/worktree=%v", name, worktree), func(t *testing.T) {
				rt, data := testRuntime(t)
				t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
				// This is deliberately not a git repository: CLI selection must
				// fail before worktree acquisition or session persistence begins.
				opened, err := rt.OpenSessionWith("", t.TempDir(), OpenOpts{Harness: name, Worktree: worktree})
				unavailable := errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound)
				if name == "unregistered" {
					unavailable = err != nil && err.Error() == `unknown harness "unregistered"`
				}
				if !unavailable || opened != (Session{}) {
					t.Fatalf("unavailable-agent result changed: session=%+v err=%v", opened, err)
				}
				infos, err := rt.ListSessions("", 0)
				if err != nil || len(infos) != 0 {
					t.Fatalf("failed creation left a session: %+v, %v", infos, err)
				}
				entries, err := os.ReadDir(filepath.Join(data, "worktrees"))
				if (err != nil && !os.IsNotExist(err)) || len(entries) != 0 {
					t.Fatalf("failed creation left worktree state: %v, %v", entries, err)
				}
			})
		}
	}
}
