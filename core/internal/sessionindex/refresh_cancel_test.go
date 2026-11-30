package sessionindex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/transcript"
)

func TestQueuedRefreshCanBeCancelled(t *testing.T) {
	for _, mode := range []string{"cancel", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			idx := openIndex(t)
			ctx := context.Background()
			if err := idx.ReplaceSession(ctx, "kept", docs("kept", "/fixture", "unmodifiedword")); err != nil {
				t.Fatal(err)
			}
			data := t.TempDir()
			source := Source{Store: transcript.NewStore(filepath.Join(data, "sessions")), DataDir: data}
			gate := idx.refreshGate()
			gate <- struct{}{}
			release := sync.OnceFunc(func() { <-gate })
			defer release()
			var cancel context.CancelFunc
			if mode == "deadline" {
				ctx, cancel = context.WithTimeout(ctx, 25*time.Millisecond)
			} else {
				ctx, cancel = context.WithCancel(ctx)
			}
			defer cancel()
			type result struct {
				wrote int
				err   error
			}
			started := make(chan struct{})
			done := make(chan result, 1)
			go func() {
				close(started)
				n, err := idx.Refresh(ctx, source)
				done <- result{n, err}
			}()
			joined := false
			defer func() {
				release()
				if !joined {
					<-done
				}
			}()
			<-started
			if mode == "cancel" {
				cancel()
			}
			<-ctx.Done()
			deadline := time.NewTimer(2 * time.Second)
			defer deadline.Stop()
			select {
			case got := <-done:
				joined = true
				if got.wrote != 0 || !errors.Is(got.err, ctx.Err()) {
					t.Fatalf("cancelled refresh returned %d, %v", got.wrote, got.err)
				}
			case <-deadline.C:
				t.Fatal("cancelled refresh stayed queued behind another refresh")
			}
			hits, err := idx.Search(context.Background(), "unmodifiedword", "", "", 5)
			if err != nil || len(hits) != 1 || hits[0].SessionID != "kept" {
				t.Fatalf("cancelled refresh changed the index: %+v, %v", hits, err)
			}
			release()
			if n, err := idx.Refresh(context.Background(), source); n != 0 || err != nil {
				t.Fatalf("next refresh could not run: %d, %v", n, err)
			}
			if hits, err := idx.Search(context.Background(), "unmodifiedword", "", "", 5); len(hits) != 0 || err != nil {
				t.Fatalf("next refresh did not remove stale rows: %+v, %v", hits, err)
			}
		})
	}
}

func TestInterruptedRefreshDoesNotReadSource(t *testing.T) {
	for _, mode := range []string{"cancelled", "expired"} {
		t.Run(mode, func(t *testing.T) {
			idx := openIndex(t)
			// A cancelled operation should stop before discovering a source
			// error, rather than touching the filesystem and returning that error.
			file := filepath.Join(t.TempDir(), "not-a-directory")
			if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			var cancel context.CancelFunc
			if mode == "expired" {
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
			} else {
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			defer cancel()
			source := Source{Store: transcript.NewStore("unused"), DataDir: file}
			if n, err := idx.Refresh(ctx, source); n != 0 || !errors.Is(err, ctx.Err()) {
				t.Fatalf("interrupted refresh returned %d, %v; want %v", n, err, ctx.Err())
			}
		})
	}
}

func TestRefreshNoOpAndClosedIndexResults(t *testing.T) {
	var idx Index
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data := t.TempDir()
	store := transcript.NewStore(filepath.Join(data, "sessions"))
	for _, source := range []Source{{}, {DataDir: data}, {Store: store}} {
		if n, err := idx.Refresh(ctx, source); n != 0 || err != nil {
			t.Fatalf("no-op source changed: %+v returned %d, %v", source, n, err)
		}
	}
	if n, err := idx.Refresh(context.Background(), Source{Store: store, DataDir: data}); n != 0 || err == nil || err.Error() != "io: session index is closed" {
		t.Fatalf("closed index refresh changed: %d, %v", n, err)
	}
}

func TestInterruptedRefreshDoesNotWaitForDatabaseMutex(t *testing.T) {
	idx := openIndex(t)
	data := t.TempDir()
	source := Source{Store: transcript.NewStore(filepath.Join(data, "sessions")), DataDir: data}
	idx.mu.Lock()
	release := sync.OnceFunc(idx.mu.Unlock)
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	type result struct {
		wrote int
		err   error
	}
	done := make(chan result, 1)
	go func() {
		n, err := idx.Refresh(ctx, source)
		done <- result{n, err}
	}()
	joined := false
	defer func() {
		release()
		if !joined {
			<-done
		}
	}()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	select {
	case got := <-done:
		joined = true
		if got.wrote != 0 || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("interrupted refresh returned %d, %v", got.wrote, got.err)
		}
	case <-deadline.C:
		t.Fatal("cancelled refresh waited for the database mutex")
	}
}
