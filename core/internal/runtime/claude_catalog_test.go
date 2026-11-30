package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/claude"
)

func TestClaudeCatalogStatusKeepsMetadataAndSuccessfulCache(t *testing.T) {
	rt, _ := claudeRuntime(t)
	bin := os.Getenv(claude.BinEnv)
	shallow := rt.ClaudeStatus(false)
	if !shallow.Installed || shallow.LoggedIn || shallow.Error != "" || len(shallow.Models) != 0 || len(shallow.Permissions) != 0 {
		t.Fatalf("shallow status changed: %+v", shallow)
	}
	status := rt.ClaudeStatus(true)
	if !status.Installed || !status.LoggedIn || status.Account != "claude.ai" || status.Version != "2.1.326" || status.Error != "" {
		t.Fatalf("deep status changed: %+v", status)
	}
	if len(status.Models) != 1 || status.Models[0].ID != "claude-haiku-5-5" || !status.Models[0].IsDefault || !reflect.DeepEqual(status.Models[0].Efforts, []string{"low", "high"}) || !reflect.DeepEqual(status.Permissions, []string{"read-only", "full-access"}) {
		t.Fatalf("catalog model or permission metadata changed: %+v", status)
	}
	// FindBinary still runs for cached status. A different, present executable
	// that cannot initialize makes an accidental cache miss observable.
	t.Setenv(claude.BinEnv, invalidClaudeCatalogCLI(t))
	if got := rt.ClaudeStatus(true); !reflect.DeepEqual(got, status) {
		t.Fatalf("fresh cached status launched the replacement CLI: %+v", got)
	}
	t.Setenv(claude.BinEnv, bin)
}

func TestClaudeCatalogCommandsAreCachedPerFolderAndRetryFailures(t *testing.T) {
	rt, _ := claudeRuntime(t)
	bin := os.Getenv(claude.BinEnv)
	first, second := t.TempDir(), t.TempDir()
	want := []ClaudeCommand{{Name: "review", Description: "Review code", ArgumentHint: "[target]"}}
	if got, err := rt.ClaudeCommands(first); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("first folder commands = %+v, %v", got, err)
	}
	t.Setenv(claude.BinEnv, invalidClaudeCatalogCLI(t))
	if got, err := rt.ClaudeCommands(first); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("cached folder launched the replacement CLI: %+v, %v", got, err)
	}
	if _, err := rt.ClaudeCommands(second); err == nil {
		t.Fatal("a different folder incorrectly reused the first folder's commands")
	}
	t.Setenv(claude.BinEnv, bin)
	if got, err := rt.ClaudeCommands(second); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("failed folder lookup was cached: %+v, %v", got, err)
	}
	if got, err := rt.ClaudeCommands(""); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("empty folder did not use the temporary directory: %+v, %v", got, err)
	}
	t.Setenv(claude.BinEnv, invalidClaudeCatalogCLI(t))
	if got, err := rt.ClaudeCommands(os.TempDir()); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("empty and temporary folders did not share their cache: %+v, %v", got, err)
	}
}

func TestClaudeCatalogStatusDoesNotCacheAnAuthFailure(t *testing.T) {
	rt, _ := claudeRuntime(t)
	bin := os.Getenv(claude.BinEnv)
	t.Setenv(claude.BinEnv, invalidClaudeCatalogCLI(t))
	if got := rt.ClaudeStatus(true); !got.Installed || got.LoggedIn || got.Error != "Claude Code is not signed in: run `claude auth login` in a terminal" {
		t.Fatalf("failed auth status changed: %+v", got)
	}
	t.Setenv(claude.BinEnv, bin)
	if got := rt.ClaudeStatus(true); !got.Installed || !got.LoggedIn || got.Error != "" {
		t.Fatalf("auth failure prevented retry: %+v", got)
	}
}

func invalidClaudeCatalogCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "invalid-cli.exe")
	if err := atomicfile.Write(bin, []byte("not an executable image\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestClaudeCatalogAfterCancellationKeepsCachedStatusAndRefusesCommandLaunch(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		name := "runtime cancellation"
		if shutdown {
			name = "shutdown"
		}
		t.Run(name, func(t *testing.T) {
			rt, _ := testRuntime(t)
			t.Cleanup(func() { rt.ShutdownTurns(time.Second) })
			bin := filepath.Join(t.TempDir(), "invalid-cli.exe")
			if err := atomicfile.Write(bin, []byte("not an executable image\n")); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(claude.BinEnv, bin)
			cached := claude.Status{Installed: true, LoggedIn: true, Models: []claude.Model{}, Permissions: []string{"read-only", "full-access"}}
			if _, err := rt.claudeCatalog.status.get(claudeStatusTTL, func() (claude.Status, error) { return cached, nil }); err != nil {
				t.Fatal(err)
			}
			if shutdown {
				rt.ShutdownTurns(time.Second)
			} else {
				rt.sideCancel()
			}
			if got := rt.ClaudeStatus(true); !reflect.DeepEqual(got, cached) {
				t.Fatalf("cancellation changed cached status: %+v", got)
			}
			if _, err := rt.ClaudeCommands(t.TempDir()); !errors.Is(err, context.Canceled) || err.Error() != "initialize Claude Code: context canceled" {
				t.Fatalf("cancelled metadata load attempted process execution: %v", err)
			}
		})
	}
}
