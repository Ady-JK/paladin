package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ady-JK/paladin/core/internal/atomicfile"
)

func TestStartDoneContextDoesNotAttemptProcessLaunch(t *testing.T) {
	// An executable path with an invalid image makes attempted execution
	// observable without a child racing to write a marker before being killed.
	bin := filepath.Join(t.TempDir(), "invalid-cli.exe")
	if err := atomicfile.Write(bin, []byte("not an executable image\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(BinEnv, bin)
	for _, tc := range []struct {
		name    string
		expired bool
		want    error
	}{{"cancelled", false, context.Canceled}, {"expired", true, context.DeadlineExceeded}} {
		t.Run(tc.name, func(t *testing.T) {
			var ctx context.Context
			var cancel context.CancelFunc
			if tc.expired {
				ctx, cancel = context.WithDeadline(context.Background(), time.Unix(0, 0))
			} else {
				ctx, cancel = context.WithCancel(context.Background())
				cancel()
			}
			defer cancel()
			client, err := Start(ctx, Options{Cwd: t.TempDir()}, nil)
			if client != nil {
				client.Close()
				t.Fatal("cancelled initialization returned a client")
			}
			if !errors.Is(err, tc.want) || err.Error() != "initialize Claude Code: "+tc.want.Error() {
				t.Fatalf("completed context reached process execution: %v", err)
			}
		})
	}
}

func TestStartDoneContextKeepsBinaryAndWorkspaceValidation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	root := t.TempDir()
	missing := filepath.Join(root, "missing-cli")
	t.Setenv(BinEnv, missing)
	_, missingErr := FindBinary()
	if missingErr == nil {
		t.Fatal("fixture executable unexpectedly exists")
	}
	if _, err := Start(ctx, Options{Cwd: root}, nil); err == nil || err.Error() != missingErr.Error() {
		t.Fatalf("missing executable error changed: %v", err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(BinEnv, bin)
	if _, err := Start(ctx, Options{Cwd: filepath.Join(root, "missing-workspace")}, nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing workspace error changed: %v", err)
	}
	if _, err := Start(ctx, Options{Cwd: bin}, nil); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("non-directory workspace error changed: %v", err)
	}
}

func TestInitializedClientOutlivesItsInitializationContext(t *testing.T) {
	fakeCLI(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := Start(ctx, Options{Cwd: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	cancel()
	callCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if _, err := client.Call(callCtx, map[string]any{"subtype": "test_user_prompt_count"}); err != nil {
		t.Fatalf("initialization cancellation retired the reusable client: %v", err)
	}
	if err := client.Prompt("hello", "after-initialization"); err != nil {
		t.Fatal(err)
	}
	if result := nextResult(t, client); result.Str("result") != "hello world" || result.Bool("is_error") {
		t.Fatalf("client could not run a later turn: %v", result)
	}
}

func waitClientSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

func waitControlFinished(t *testing.T, c *Client, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		_, active := c.requests[id]
		c.mu.Unlock()
		if !active {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled control handler did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestControlCancellationKeepsTheReaderResponsive(t *testing.T) {
	fakeCLI(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	started, cancelled := make(chan struct{}), make(chan struct{})
	c, err := Start(ctx, Options{Cwd: t.TempDir()}, func(ctx context.Context, _ Raw) (any, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Prompt("ask-test", "question"); err != nil {
		t.Fatal(err)
	}
	waitClientSignal(t, started, "the control callback")
	if _, err := c.Call(ctx, map[string]any{"subtype": "set_model"}); err != nil {
		t.Fatalf("pending permission blocked an ordinary reply: %v", err)
	}
	if _, err := c.Call(ctx, map[string]any{"subtype": "test_cancel_control"}); err != nil {
		t.Fatal(err)
	}
	waitClientSignal(t, cancelled, "control cancellation")
	// The callback returning does not join the worker. Wait for its cleanup
	// before asking the fake whether any stale reply was written to the pipe.
	waitControlFinished(t, c, "question")
	status, err := c.Call(ctx, map[string]any{"subtype": "test_host_response_count"})
	if err != nil || status.JSON("count") != "0" {
		t.Fatalf("cancelled control request sent a response: %s, %v", status.JSON("count"), err)
	}
}

func TestCloseCancelsControlsReleasesCallsAndReapsTheProcess(t *testing.T) {
	fakeCLI(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	started, cancelled := make(chan struct{}), make(chan struct{})
	c, err := Start(ctx, Options{Cwd: t.TempDir()}, func(ctx context.Context, _ Raw) (any, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Prompt("ask-test", "question"); err != nil {
		t.Fatal(err)
	}
	waitClientSignal(t, started, "the control callback")
	result := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, map[string]any{"subtype": "test_hold_reply"})
		result <- err
	}()
	for {
		if event, ok := c.Subscription().Next(); ok {
			if event.Str("subtype") == "holding_reply" {
				break
			}
			continue
		}
		select {
		case <-c.Subscription().Wake():
		case <-ctx.Done():
			t.Fatal("fake did not accept the pending control call")
		}
	}
	c.Close()
	waitClientSignal(t, cancelled, "callback shutdown")
	waitClientSignal(t, c.Done(), "client shutdown")
	if c.cmd.ProcessState == nil {
		t.Fatal("client Done closed before process reaping")
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("pending call error = %v, want ErrClosed", err)
		}
	case <-ctx.Done():
		t.Fatal("closing the client left a pending call blocked")
	}
	waitControlFinished(t, c, "question")
	c.mu.Lock()
	pending := len(c.pending)
	c.mu.Unlock()
	if pending != 0 {
		t.Fatalf("client retained %d completed calls", pending)
	}
}

func TestClientDrainsFinalOutputBeforeReportingProcessExit(t *testing.T) {
	fakeCLI(t, "final-exit")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := Start(ctx, Options{Cwd: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Prompt("finish", "final"); err != nil {
		t.Fatal(err)
	}
	waitClientSignal(t, c.Done(), "final process output")
	want := strings.Repeat("final ", 20000)
	found := false
	for {
		event, ok := c.Subscription().Next()
		if !ok {
			break
		}
		if event.Str("type") == "result" {
			if found || event.Str("result") != want {
				t.Fatal("final result was duplicated or truncated")
			}
			found = true
		}
	}
	if !found || c.Err() != nil || c.cmd.ProcessState == nil {
		t.Fatalf("final output missing or process not reaped: found=%v err=%v", found, c.Err())
	}
}
