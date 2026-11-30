package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/codex"
)

func TestCodexMetadataCancellationLifetime(t *testing.T) {
	for _, tc := range []struct {
		name, method, lookup string
		warm                 bool
	}{
		{"status startup", "initialize", "status", false},
		{"models startup", "initialize", "models", false},
		{"status RPC", "account/read", "status", true},
		{"models RPC", "model/list", "models", true},
		{"skills startup", "initialize", "skills", false},
		{"threads startup", "initialize", "threads", false},
		{"skills RPC", "skills/list", "skills", true},
		{"threads RPC", "thread/list", "threads", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, _, logPath := codexRuntime(t, "metadata-stall")
			gate := filepath.Join(t.TempDir(), "reply-gate")
			t.Setenv(fakeCodexHoldMethod, tc.method)
			t.Setenv(fakeCodexReplyGate, gate)
			var client *codex.Client
			if tc.warm {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				var err error
				client, err = rt.codex.Client(ctx)
				if err != nil {
					t.Fatal(err)
				}
			}
			var status codex.Status
			var models []codex.Model
			var readErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				switch tc.lookup {
				case "models":
					models = rt.codexModels()
				case "status":
					status = rt.CodexStatus(true)
				case "skills":
					_, readErr = rt.CodexSkills("")
				case "threads":
					_, readErr = rt.CodexThreads(CodexThreadQuery{})
				}
			}()
			// Release and join even against the old background-context path.
			// Close afterwards so a late startup cannot install an unowned client.
			t.Cleanup(func() {
				if err := atomicfile.Write(gate, nil); err != nil {
					t.Error(err)
				}
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("metadata caller did not finish during cleanup")
				}
				rt.ShutdownTurns(time.Second)
			})
			deadline := time.Now().Add(5 * time.Second)
			for !strings.Contains(fakeLog(t, logPath), tc.method+" reply withheld") {
				if time.Now().After(deadline) {
					t.Fatal("metadata request did not reach the fake CLI gate")
				}
				time.Sleep(10 * time.Millisecond)
			}
			rt.sideCancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("runtime cancellation did not release the metadata caller")
			}
			switch tc.lookup {
			case "models":
				if models != nil {
					t.Fatalf("cancelled models = %+v, want nil", models)
				}
			case "status":
				if !status.Installed || status.Error != context.Canceled.Error() {
					t.Fatalf("cancelled status changed: %+v", status)
				}
			default:
				if !errors.Is(readErr, context.Canceled) {
					t.Fatalf("cancelled %s error = %v, want context cancellation", tc.lookup, readErr)
				}
			}
			if client == nil {
				if rt.codex.Live() != nil {
					t.Fatal("cancelled startup installed a client")
				}
			} else {
				if rt.codex.Live() != client {
					t.Fatal("metadata cancellation replaced the shared client")
				}
				select {
				case <-client.Done():
					t.Fatal("metadata cancellation retired the shared client")
				default:
				}
				if err := atomicfile.Write(gate, nil); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := client.Call(ctx, "configRequirements/read", nil, nil); err != nil {
					t.Fatalf("shared client failed after cancelled metadata: %v", err)
				}
			}
			if text := fakeLog(t, logPath); strings.Contains(text, "turn/start") || strings.Contains(text, "thread/start") {
				t.Fatal("metadata lookup started a model turn or session")
			}
		})
	}
}
