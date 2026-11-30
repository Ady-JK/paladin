// Package claude drives the user's Claude Code CLI over its bidirectional
// stream-json protocol. It does not embed an SDK or manage authentication.
package claude

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var ErrClosed = errors.New("claude Code is not running")

type Client struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	writeMu   sync.Mutex
	mu        sync.Mutex
	pending   map[string]chan Raw
	requests  map[string]context.CancelFunc
	next      atomic.Uint64
	sub       *Subscription
	done      chan struct{}
	stop      context.CancelFunc
	closeOnce sync.Once
	err       error
	stderr    strings.Builder
	Info      Raw
	// Control is called concurrently for CLI requests; it must respect ctx.
	Control func(context.Context, Raw) (any, error)
}

func Start(ctx context.Context, opts Options, control func(context.Context, Raw) (any, error)) (*Client, error) {
	bin, err := FindBinary()
	if err != nil {
		return nil, err
	}
	args := []string{"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages", "--replay-user-messages", "--forward-subagent-text", "--include-hook-events", "--permission-prompt-tool", "stdio"}
	if opts.PermissionMode != "" {
		args = append(args, "--permission-mode", opts.PermissionMode)
	}
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	if opts.Effort != "" {
		args = append(args, "--effort", opts.Effort)
	}
	if opts.Resume != "" {
		args = append(args, "--resume="+opts.Resume)
	} else if opts.SessionID != "" {
		args = append(args, "--session-id="+opts.SessionID)
	}
	if opts.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", opts.SystemPrompt)
	}
	if opts.MaxBudget > 0 {
		args = append(args, "--max-budget-usd", fmt.Sprint(opts.MaxBudget))
	}
	if opts.ForkSession {
		args = append(args, "--fork-session")
	}
	if opts.ResumeAt != "" {
		args = append(args, "--resume-session-at="+opts.ResumeAt)
	}
	if opts.Cwd != "" {
		st, err := os.Stat(opts.Cwd)
		if err != nil {
			return nil, fmt.Errorf("claude workspace %q is unavailable: %w", opts.Cwd, err)
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("claude workspace %q is not a directory", opts.Cwd)
		}
	}
	// Cached metadata work can reach startup after its runtime has shut down.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("initialize Claude Code: %w", err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = opts.Cwd
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CLAUDECODE=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "CLAUDE_CODE_SDK_READS_SESSION_STATE=1")
	prepareProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	// Wait must not close stdout before the last result has been drained.
	lifetime, stop := context.WithCancel(context.Background())
	c := &Client{cmd: cmd, stdin: stdin, pending: map[string]chan Raw{}, requests: map[string]context.CancelFunc{}, sub: newSubscription(), done: make(chan struct{}), stop: stop, Control: control}
	cmd.Stderr = writerFunc(func(b []byte) (int, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.stderr.Len() < 8192 {
			c.stderr.Write(b[:min(len(b), 8192-c.stderr.Len())])
		}
		return len(b), nil
	})
	cmd.WaitDelay = 2 * time.Second // a grandchild holding stderr must not hide the exit
	if err = cmd.Start(); err != nil {
		stop()
		_ = stdin.Close()
		return nil, err
	}
	go c.read(lifetime, stdout)
	var info Raw
	info, err = c.Call(ctx, map[string]any{"subtype": "initialize", "hooks": opts.Hooks})
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("initialize Claude Code: %w", err)
	}
	if len(opts.Hooks) > 0 && (!info.Bool("hook_on_failure_supported") || info["hooks_applied"] != nil && !info.Bool("hooks_applied")) {
		c.Close()
		return nil, errors.New("claude code must support fail-closed host hooks; update the CLI before using it in Paladin")
	}
	c.Info = info
	return c, nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }
func (c *Client) Done() <-chan struct{}          { return c.done }
func (c *Client) Subscription() *Subscription    { return c.sub }
func (c *Client) Err() error                     { c.mu.Lock(); defer c.mu.Unlock(); return c.err }
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		c.stop()
		// Closing the pipe unblocks an in-flight writer; never wait for its lock.
		_ = c.stdin.Close()
		select {
		case <-c.done:
			return
		case <-time.After(2 * time.Second):
		}
		c.stop()
		terminateProcess(c.cmd)
		select {
		case <-c.done:
			return
		case <-time.After(3 * time.Second):
		}
		killProcess(c.cmd)
		<-c.done
	})
}
func (c *Client) Models() []Model {
	out := []Model{}
	seen := map[string]bool{}
	for _, m := range c.Info.List("models") {
		id := m.Str("resolvedModel")
		if id == "" {
			id = m.Str("value")
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, Model{ID: id, DisplayName: m.Str("displayName"), Description: m.Str("description"), Efforts: m.Strings("supportedEffortLevels"), IsDefault: m.Str("value") == "default"})
	}
	return out
}
