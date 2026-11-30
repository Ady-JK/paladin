// Metadata discovery and caching for the Claude Code integration.

package runtime

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/Ady-JK/paladin/core/internal/claude"
)

// claudeCatalog caches what launching the Claude CLI reveals (sign-in, models,
// and per-folder commands). Each launch takes seconds, so a chat switch must
// not pay for it again: see staleCache.
type claudeCatalog struct {
	status   staleCache[claude.Status]
	mu       sync.Mutex
	commands map[string]*staleCache[[]ClaudeCommand]
	warmups  claudeWarmups
}

const (
	claudeStatusTTL   = time.Minute
	claudeCommandsTTL = 5 * time.Minute
)

func (r *AgentRuntime) ClaudeStatus(deep bool) claude.Status {
	st := claude.Status{Models: []claude.Model{}, Permissions: []string{}}
	bin, err := claude.FindBinary()
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Installed = true
	if !deep {
		return st
	}
	// A failed load comes back as the status carrying its error and is not kept.
	loaded, _ := r.claudeCatalog.status.get(claudeStatusTTL, func() (claude.Status, error) {
		out := r.loadClaudeStatus(bin)
		if out.Error != "" {
			return out, errors.New(out.Error)
		}
		return out, nil
	})
	return loaded
}

// loadClaudeStatus launches the CLI to read sign-in state and the model list.
func (r *AgentRuntime) loadClaudeStatus(bin string) claude.Status {
	st := claude.Status{Installed: true, Models: []claude.Model{}, Permissions: []string{}}
	ctx, cancel := context.WithTimeout(r.sideCtx, 45*time.Second)
	defer cancel()
	data, err := claude.AuthStatus(ctx, bin)
	if err != nil {
		st.Error = "Claude Code is not signed in: run `claude auth login` in a terminal"
		return st
	}
	auth := claude.Decode(data)
	st.LoggedIn = auth.Bool("loggedIn")
	st.Account = auth.Str("authMethod")
	if !st.LoggedIn {
		st.Error = "Claude Code is not signed in: run `claude auth login` in a terminal"
		return st
	}
	c, err := claude.Start(ctx, claude.Options{Cwd: os.TempDir(), PermissionMode: "default"}, nil)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	defer c.Close()
	st.Version = c.Info.Str("claude_code_version")
	st.Models = c.Models()
	st.Permissions = []string{"read-only", "full-access"}
	return st
}

// runClaudeRefresh admits a stale cache's refresh under the same owner as the
// scheduled warm-ups, so shutdown cancels and joins it.
func (r *AgentRuntime) runClaudeRefresh(run func()) bool {
	return r.claudeCatalog.warmups.start(r.sideCtx, run)
}

// WarmClaude loads the status and the folder's commands in the background, so
// the first switch to a Claude chat finds them already read.
func (r *AgentRuntime) WarmClaude(cwd string) {
	r.claudeCatalog.warmups.start(r.sideCtx, func() {
		if st := r.ClaudeStatus(true); st.Error != "" {
			return
		}
		_, _ = r.ClaudeCommands(cwd)
	})
}

type ClaudeCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	ArgumentHint string `json:"argumentHint,omitempty"`
}

func (r *AgentRuntime) ClaudeCommands(cwd string) ([]ClaudeCommand, error) {
	if cwd == "" {
		cwd = os.TempDir()
	}
	r.claudeCatalog.mu.Lock()
	if r.claudeCatalog.commands == nil {
		r.claudeCatalog.commands = map[string]*staleCache[[]ClaudeCommand]{}
	}
	cache := r.claudeCatalog.commands[cwd]
	if cache == nil {
		cache = &staleCache[[]ClaudeCommand]{background: r.runClaudeRefresh}
		r.claudeCatalog.commands[cwd] = cache
	}
	r.claudeCatalog.mu.Unlock()
	return cache.get(claudeCommandsTTL, func() ([]ClaudeCommand, error) { return r.loadClaudeCommands(cwd) })
}

// loadClaudeCommands launches the CLI in cwd to read the commands it offers there.
func (r *AgentRuntime) loadClaudeCommands(cwd string) ([]ClaudeCommand, error) {
	ctx, cancel := context.WithTimeout(r.sideCtx, 45*time.Second)
	defer cancel()
	c, err := claude.Start(ctx, claude.Options{Cwd: cwd, PermissionMode: "default"}, nil)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	commands := []ClaudeCommand{}
	for _, cmd := range c.Info.List("commands") {
		commands = append(commands, ClaudeCommand{Name: cmd.Str("name"), Description: cmd.Str("description"), ArgumentHint: cmd.Str("argumentHint")})
	}
	return commands, nil
}
