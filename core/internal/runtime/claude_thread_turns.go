package runtime

import (
	"context"
	"errors"

	"github.com/Ady-JK/paladin/core/internal/agent"
	"github.com/Ady-JK/paladin/core/internal/claude"
)

// acquire transfers queue reading to a turn and wakes controls waiting for it.
// Callback registration and release share th.mu so release can join that run
// without racing a new callback registration against it.
func (th *claudeThread) acquire(run *claudeRun) error {
	th.mu.Lock()
	if th.run != nil {
		th.mu.Unlock()
		return errors.New("claude session already has an active turn")
	}
	th.run = run
	th.adopting = false
	if th.ready != nil {
		close(th.ready)
		th.ready = nil
	}
	th.mu.Unlock()
	return nil
}

func (th *claudeThread) control(ctx context.Context, request claude.Raw) (any, error) {
	for {
		th.mu.Lock()
		run := th.run
		if run != nil {
			run.callbacks.Add(1)
			th.mu.Unlock()
			defer run.callbacks.Done()
			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(run.callbackCtx, cancel)
			defer stop()
			return run.control(cctx, request)
		}
		if th.ready == nil {
			th.ready = make(chan struct{})
		}
		ready := th.ready
		start := !th.adopting
		th.adopting = true
		th.mu.Unlock()
		if start {
			if err := th.adopt(); err != nil {
				th.mu.Lock()
				th.adopting = false
				th.mu.Unlock()
				return nil, err
			}
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
func (th *claudeThread) release() {
	th.mu.Lock()
	run := th.run
	th.run = nil
	if th.ready == nil {
		th.ready = make(chan struct{})
	}
	th.mu.Unlock()
	if run != nil {
		run.cancelCallbacks()
		run.callbacks.Wait()
	}
	select {
	case th.kick <- struct{}{}:
	default:
	}
}
func (th *claudeThread) adopt() error {
	settings := th.r.subagents.settingsFor(th.sessionID, th.cwd)
	provider := HarnessClaude
	_, done, err := th.r.hub.Submit(agent.Request{SessionID: th.sessionID, Cwd: th.cwd, Provider: &provider, Model: settings.Model, Permissions: settings.Permissions, Mode: settings.Mode, Resume: true}, SubmitOpts{})
	if err != nil {
		return err
	}
	go func() {
		<-done
		th.mu.Lock()
		failed := th.adopting && th.run == nil
		th.mu.Unlock()
		if failed {
			// A cancelled queued adoption or startup failure never acquired the
			// stream. Retire it so callbacks cannot wait on readiness forever.
			th.client.Close()
			th.mu.Lock()
			th.adopting = false
			if th.ready != nil {
				close(th.ready)
				th.ready = nil
			}
			th.mu.Unlock()
		}
	}()
	return nil
}

func (th *claudeThread) watch() {
	for {
		select {
		case <-th.sub.Wake():
		case <-th.kick:
		case <-th.client.Done():
			return
		}
		for {
			th.mu.Lock()
			if th.run != nil || th.adopting {
				th.mu.Unlock()
				break
			}
			raw, ok := th.sub.Peek()
			if !ok {
				th.mu.Unlock()
				break
			}
			if raw.Str("type") == "assistant" || raw.Str("type") == "stream_event" {
				th.adopting = true
				th.mu.Unlock()
				if err := th.adopt(); err != nil {
					th.mu.Lock()
					th.adopting = false
					th.mu.Unlock()
					_, _ = th.sub.Next()
				}
				break
			}
			_, _ = th.sub.Next()
			th.mu.Unlock()
			if err := th.taskEvent(raw, nil); err != nil {
				th.r.hub.PublishSession(th.sessionID, "session/refresh")
			}
		}
	}
}
