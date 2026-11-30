// Package runtime owns the AgentRuntime: sessions, providers, the
// agent turn entry point, and the model catalog refresh.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Ady-JK/paladin/core/internal/agent"
	"github.com/Ady-JK/paladin/core/internal/atomicfile"
	"github.com/Ady-JK/paladin/core/internal/codex"
	"github.com/Ady-JK/paladin/core/internal/config"
	"github.com/Ady-JK/paladin/core/internal/hooks"
	"github.com/Ady-JK/paladin/core/internal/inference"
	"github.com/Ady-JK/paladin/core/internal/lsp"
	"github.com/Ady-JK/paladin/core/internal/mcp"
	"github.com/Ady-JK/paladin/core/internal/memory"
	"github.com/Ady-JK/paladin/core/internal/permission"
	"github.com/Ady-JK/paladin/core/internal/sessionindex"
	"github.com/Ady-JK/paladin/core/internal/snapshot"
	"github.com/Ady-JK/paladin/core/internal/tools"
	"github.com/Ady-JK/paladin/core/internal/transcript"
	"github.com/Ady-JK/paladin/core/internal/worktree"
)

type Settings struct {
	// MaxConcurrentTurns caps turns running at once across sessions;
	// extra turns wait in the hub queue. 0 means the default.
	MaxConcurrentTurns uint32 `json:"maxConcurrentTurns,omitempty"`
	// DefaultBudgetUsd is the spend limit for sessions without their
	// own; 0 means none.
	DefaultBudgetUsd float64 `json:"defaultBudgetUsd,omitempty"`
	// ThinkingLevels is each model's reasoning effort, by provider then
	// model; absent means the provider default.
	ThinkingLevels map[string]map[string]string  `json:"thinkingLevels,omitempty"`
	CompactPercent map[string]map[string]float64 `json:"compactPercent,omitempty"`
	ContextInputs  map[string]map[string]int64   `json:"contextInputs,omitempty"`
	// ContextWindows is the window a harness last reported for each model,
	// by harness then model, so a new session shows it before its first turn.
	ContextWindows map[string]map[string]int64 `json:"contextWindows,omitempty"`
	// ServiceTiers is the speed tier chosen for each model of a harness
	// (Codex's fast mode), by harness then model; absent means the default.
	ServiceTiers map[string]map[string]string `json:"serviceTiers,omitempty"`
	// MaxSubagents caps a session's queued or running children; 0
	// means the default.
	MaxSubagents int `json:"maxSubagents,omitempty"`
	// FormatOnWrite runs the project's formatter after write and edit;
	// absent means on.
	FormatOnWrite *bool `json:"formatOnWrite,omitempty"`
	// LspDiagnostics asks installed language servers for errors after
	// write and edit; absent means on.
	LspDiagnostics *bool `json:"lspDiagnostics,omitempty"`
	// DisabledSkills turns skills off by name (skills.Disabled reads it).
	DisabledSkills []string `json:"disabledSkills,omitempty"`
	// Web tunes web_fetch and the browser's external sites.
	Web WebSettings `json:"web,omitzero"`
}

// WebSettings are the user's web access options.
type WebSettings struct {
	// AllowPrivateNetwork lets web tools reach private and internal
	// addresses (intranet sites).
	AllowPrivateNetwork bool `json:"allowPrivateNetwork,omitempty"`
	// TimeoutMs, MaxBytes and MaxChars bound one fetch; 0 means the
	// defaults (30 s, 5 MB, 40 000 characters per chunk).
	TimeoutMs int `json:"timeoutMs,omitempty"`
	MaxBytes  int `json:"maxBytes,omitempty"`
	MaxChars  int `json:"maxChars,omitempty"`
}

func (w WebSettings) options() tools.WebOptions {
	return tools.WebOptions{AllowPrivate: w.AllowPrivateNetwork, TimeoutMs: w.TimeoutMs, MaxBytes: w.MaxBytes, MaxChars: w.MaxChars}
}

// formatOnWrite reports the setting, defaulting to on.
func (s Settings) formatOnWrite() bool { return s.FormatOnWrite == nil || *s.FormatOnWrite }

// lspDiagnostics reports the setting, defaulting to on.
func (s Settings) lspDiagnostics() bool { return s.LspDiagnostics == nil || *s.LspDiagnostics }

type AgentRuntime struct {
	dataDir         string
	liveTrees       sync.Map     // repo dir -> *liveTree, see currentTree
	compares        compareCache // tree pair -> what changed, see compare
	config          config.Config
	settingsMu      sync.Mutex
	settingsCacheMu sync.Mutex
	settingsCache   settingsCacheEntry
	ideCheckMu      sync.Mutex
	ideCheckCache   map[string]ideFileFingerprint
	store           *config.Store
	transcripts     *transcript.Store
	historyCache    historyCache
	// codexRepaired holds the sessions already checked for commands whose outcome
	// their transcript never got.
	codexRepaired   sync.Map
	codexSync       sync.Map // session id -> *codexSyncState
	openSyncs       openSessionSyncs
	sessionIndex    *sessionindex.Index
	catalog         *tools.Catalog
	tools           *tools.Registry
	shell           *tools.ShellTool
	ask             *tools.AskTool
	browser         *tools.BrowserTool
	memory          *memory.Bank
	broker          *permission.Broker
	agents          *agent.Registry
	hub             *Hub
	codex           *codex.Manager
	codexMu         sync.Mutex // guards codexThreads only
	codexStart      keyedLock  // one session at a time starts, forks or resumes its thread
	codexLimits     codexLimitCache
	codexThreads    map[string]*codexThread
	claudeMu        sync.Mutex // guards claudeThreads only
	claudeStart     keyedLock  // one session at a time starts or reuses its CLI
	claudeThreads   map[string]*claudeThread
	claudeCatalog   claudeCatalog
	claudeDiscovery claudeDiscovery
	subagents       *subagentManager
	lsp             *lsp.Manager
	editorLsp       *lsp.Manager
	snaps           *snapshot.Store
	worktrees       *worktree.Manager
	undo            keyedLock
	jobs            *jobBook
	providersMu     sync.Mutex
	copilotMu       sync.Mutex
	copilotLogin    copilotSignIn
	refreshing      atomic.Bool
	refreshWG       sync.WaitGroup
	fetchMu         sync.RWMutex
	fetchModels     CatalogFetcher
	providerCache   map[string]inference.Provider
	// thinkingCache holds providers with a thinking level applied, so a
	// level the provider rejected stays dropped across turns.
	thinkingCache map[string]inference.Provider
	cacheMu       sync.Mutex
	mcp           *mcp.Manager
	mcpSink       atomic.Pointer[mcpSink]
	toolsMu       sync.Mutex
	toolsSink     atomic.Pointer[toolsSink]
	hooks         *hooks.Manager
	// started holds sessions whose SessionStart hooks ran in this process.
	started   map[string]bool
	startedMu sync.Mutex
	// live is each running turn's latest model input, for side questions.
	live   map[string][]inference.LlmMessage
	liveMu sync.Mutex
	// sideCtx owns side questions and external-agent metadata/discovery work
	// until shutdown; it outlives the requests that schedule that work.
	sideCtx    context.Context
	sideCancel context.CancelFunc
	// sideBusy holds side chats with a question in flight.
	sideBusy map[string]bool
	// codexDiscovery owns the background saved-thread indexer.
	codexDiscovery codexDiscovery
}

// New builds the production runtime, backed by the OS keychain. The
// PALADIN_KEYSTORE=memory override keeps sidecar tests hermetic on
// machines that have real provider keys in their desktop keyring.
func New(dataDir string, cfg config.Config) *AgentRuntime {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("PALADIN_KEYSTORE")), "memory") {
		return WithKeyStore(dataDir, cfg, config.NewMemoryKeyStore())
	}
	return WithKeyStore(dataDir, cfg, config.OsKeyStore{})
}

func WithKeyStore(dataDir string, cfg config.Config, keys config.KeyStore) *AgentRuntime {
	store := config.NewStore(dataDir, keys)
	catalog := tools.BuiltinCatalog()
	registry := catalog.Instantiate()
	shell, _ := registry.Get("shell")
	shellTool, _ := shell.(*tools.ShellTool)
	ask, _ := registry.Get("ask")
	askTool, _ := ask.(*tools.AskTool)
	bt, _ := registry.Get("browser")
	browserTool, _ := bt.(*tools.BrowserTool)
	agents := agent.NewRegistry()
	_ = agents.Register(agent.DefaultTemplate())
	r := &AgentRuntime{
		dataDir:        dataDir,
		config:         cfg,
		store:          store,
		transcripts:    transcript.NewStore(filepath.Join(dataDir, "sessions")),
		catalog:        catalog,
		tools:          registry,
		shell:          shellTool,
		ask:            askTool,
		browser:        browserTool,
		agents:         agents,
		codex:          codex.NewManager(),
		codexDiscovery: codexDiscovery{pace: 1},
		codexThreads:   map[string]*codexThread{},
		broker:         permission.NewBroker(),
		snaps:          snapshotStore(dataDir),
		worktrees:      worktree.New(filepath.Join(dataDir, "worktrees")),
		providerCache:  map[string]inference.Provider{},
		thinkingCache:  map[string]inference.Provider{},
		fetchModels:    networkModelFetcher,
		hooks:          hooks.NewManager(dataDir),
		started:        map[string]bool{},
		live:           map[string][]inference.LlmMessage{},
		sideBusy:       map[string]bool{},
	}
	r.sideCtx, r.sideCancel = context.WithCancel(context.Background())
	r.claudeCatalog.status.background = r.runClaudeRefresh
	r.jobs = newJobBook(r)
	if shellTool != nil {
		shellTool.Observe(r.jobs)
	}
	r.mcp = newMCPManager(dataDir, &r.mcpSink)
	r.lsp = lsp.NewManager(dataDir)
	r.editorLsp = lsp.NewManager(dataDir)
	r.registerKnowledgeTools()
	r.subagents = newSubagentManager(r)
	r.registerAgentTools()
	r.registerCustomizable()
	r.hub = NewHub(r.runTurn, r.maxConcurrentTurns)
	// One done-listener, chained: the subagent bookkeeping runs first
	// (results are delivered before anything else looks at the turn),
	// then the memory review loop.
	r.hub.SetOnDone(func(info TurnInfo) {
		r.subagents.onDone(info)
		r.afterTurn(info)
		r.jobs.afterTurn(info)
	})
	return r
}

func (r *AgentRuntime) settingsPath() string {
	return filepath.Join(r.dataDir, "config", "settings.json")
}

// loadSettings is the parsed settings.json. Most rounds of most turns ask
// for it, so the parse is remembered until the file's size, modification
// time or identity changes; callers only read what it returns.
func (r *AgentRuntime) loadSettings() Settings {
	info, statErr := os.Stat(r.settingsPath())
	if statErr != nil {
		return Settings{}
	}
	r.settingsCacheMu.Lock()
	defer r.settingsCacheMu.Unlock()
	if c := r.settingsCache; c.ok && c.size == info.Size() && c.mod.Equal(info.ModTime()) && os.SameFile(c.info, info) {
		return c.s
	}
	var s Settings
	if data, err := os.ReadFile(r.settingsPath()); err == nil {
		if json.Unmarshal(data, &s) != nil {
			s = Settings{}
		}
	}
	r.settingsCache = settingsCacheEntry{ok: true, size: info.Size(), mod: info.ModTime(), info: info, s: s}
	return s
}

type settingsCacheEntry struct {
	ok   bool
	size int64
	mod  time.Time
	info os.FileInfo
	s    Settings
}

// runTurn is the hub's RunFunc: it builds the default agent template
// (provider, session, history, tools, prompt) and runs one turn under
// parent. The hub has already validated req and owns tx.
func (r *AgentRuntime) runTurn(parent context.Context, req agent.Request, gate func(func() error), tx chan<- agent.ChatChunk, done <-chan struct{}) (agent.ChatOutcome, error) {
	if _, err := permission.ParsePreset(req.Permissions); err != nil {
		return agent.ChatOutcome{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	template, ok := r.agents.Default()
	if !ok {
		return agent.ChatOutcome{}, fmt.Errorf("no agent template registered")
	}
	if r.subagents.turnStarted(req) {
		// A wake turn whose results were already delivered.
		r.emitDone(tx, req.SessionID, false, nil)
		return agent.ChatOutcome{SessionID: req.SessionID}, nil
	}
	// A finished plan belongs to the finished work: the user's next
	// message drops it so the panel goes empty until the agent plans
	// the new work. Best-effort — a stale file never fails a turn.
	workspace := resolveCwd(r, req.Cwd)
	project := workspace
	var sessionStart string
	var hookEngine *hooks.Engine
	var child *subagentKind
	sess, lerr := r.transcripts.Load(req.Cwd, req.SessionID)
	if lerr == nil {
		if _, err := sess.RecoverInterrupted(); err != nil {
			return agent.ChatOutcome{}, fmt.Errorf("recover interrupted turn: %w", err)
		}
		// A pending undo becomes permanent once the user moves on.
		unlockUndo := r.undo.lock(req.SessionID)
		cerr := r.commitRevert(&sess)
		// The user's next message ends the chance to recover the state
		// before the last undo; wake, resume and compaction turns do not.
		if cerr == nil && !req.Resume && !req.Compact && sess.Meta.Subagent == nil {
			cerr = clearRecovery(sess.Dir)
		}
		unlockUndo()
		if cerr != nil {
			return agent.ChatOutcome{}, fmt.Errorf("commit revert: %w", cerr)
		}
		r.dropFinishedTodos(sess, req.Resume || req.Compact)
		if sess.Meta.Harness != nil && sess.Meta.Harness.Name == HarnessCodex && !req.Resume {
			if changed, err := r.syncCodexSession(req.SessionID, sess.Meta.Cwd, true); err != nil {
				return agent.ChatOutcome{}, fmt.Errorf("refresh codex conversation before sending: %w", err)
			} else if changed {
				r.hub.PublishSession(req.SessionID, "session/refresh")
			}
		}
		if sess.Meta.Cwd != "" {
			workspace = sess.Meta.Cwd
		}
		project = workspace
		if p := sess.Meta.ProjectCwd(); p != "" {
			project = p
		}
		hookEngine = r.hooks.Engine(project)
		if !req.Resume && !req.Compact {
			sessionStart = r.sessionStartSource(hookEngine, sess)
		}
		if !req.Resume && !req.Compact && sess.Meta.Subagent == nil {
			status := r.recordTurnSnapshot(sess, workspace)
			if status.Turn >= 0 && (status.State == "protected" || status.State == "partial") {
				defer r.finishTurnSnapshot(sess, workspace, status.Turn)
			}
			select {
			case tx <- agent.ChatChunk{SessionID: req.SessionID, Protection: &status}:
			case <-ctx.Done():
				return agent.ChatOutcome{}, ctx.Err()
			case <-done:
				return agent.ChatOutcome{}, context.Canceled
			}
		}
		if sa := sess.Meta.Subagent; sa != nil {
			kind, ok := r.subagentDefinition(sa)
			if !ok {
				return agent.ChatOutcome{}, fmt.Errorf("unknown subagent type %q", sa.Type)
			}
			child, template = &kind, kind.template()
		}
		if sess.Meta.Harness != nil {
			return r.runHarnessTurn(ctx, sess, req, workspace, gate, tx)
		}
	}
	if p := derefString(req.Provider); p == HarnessCodex {
		return agent.ChatOutcome{}, fmt.Errorf("this session runs on Paladin's own agent; start a Codex session from the sidebar to use Codex")
	} else if p == HarnessClaude {
		return agent.ChatOutcome{}, fmt.Errorf("this session runs on Paladin's own agent; start a Claude Code session from the sidebar")
	}
	var registry *tools.Registry
	if child != nil {
		var extra []tools.Tool
		if len(child.MCP) > 0 {
			extra = r.mcpTools(ctx, project)
		}
		registry = r.childToolsFrom(sess, *child, r.tools.With(extra...))
	} else {
		extra := r.mcpTools(ctx, project)
		registry = r.turnTools(req.Cwd, req.SessionID, r.tools.With(extra...))
		req.Notices = withRecall(r.memoryRecall(req, req.Cwd, sess.Dir),
			r.jobs.withNotices(req.SessionID, r.subagents.notices(req.SessionID, req.Cwd)))
	}
	// A review reminder changes with the turn count. Append it after the
	// conversation instead of changing the cacheable system prompt.
	if r.memory != nil {
		if reminder := r.memory.DueForNudge(sess.Dir); reminder != "" {
			req.Notices = withRecall([]agent.Notice{{CallID: "memory-review-reminder", Name: "memory", Content: reminder}}, req.Notices)
		}
	}
	req.Budget = r.turnBudget(req.Cwd, req.SessionID)
	settings := r.loadSettings()
	req.FormatOnWrite = settings.formatOnWrite()
	req.Web = settings.Web.options()
	// The window the provider's catalog published beats the built-in
	// table; the agent's own resolution covers the rest. The model is the
	// turn's choice, else the one the session is already on.
	selectedProvider := firstModel(req.Provider, sess.Meta.Provider)
	selectedModel := firstModel(req.Model, sess.Meta.Model)
	providerName, modelName := "", ""
	if selectedProvider != nil {
		providerName = *selectedProvider
	}
	if selectedModel != nil {
		modelName = *selectedModel
	}
	if entry, _, err := r.store.Resolve(providerName); err == nil {
		providerName = entry.Name
		if strings.TrimSpace(modelName) == "" {
			modelName = entry.Model
		}
		if strings.TrimSpace(modelName) == "" {
			modelName = r.defaultModel(entry)
		}
	}
	meta := r.store.ModelMeta(providerName, modelName)
	req.ContextWindow = selectedContextWindow(meta, modelName, settings.ContextInputs[providerName][modelName])
	req.CompactPercent = settings.CompactPercent[providerName][modelName]
	if lerr == nil && providerName != "" && modelName != "" {
		choice, err := r.sessionContextChoice(req.Cwd, req.SessionID, sess.Meta, providerName, modelName, req.ContextWindow, req.CompactPercent)
		if err != nil {
			return agent.ChatOutcome{}, fmt.Errorf("save session context choice: %w", err)
		}
		req.ContextWindow = selectedContextWindow(meta, modelName, choice.Window)
		req.CompactPercent = choice.Percent
	}
	if settings.lspDiagnostics() {
		req.Diagnose, req.Warm = r.lspHooks(ctx, req.Cwd, req.SessionID)
	}
	req.SpendLedgers = r.subagents.spendLedgers(req.Cwd, req.SessionID)
	built, err := template.Build(agent.Deps{
		Sessions:  runtimeSessions{r},
		Providers: runtimeProviders{r},
		Prompts:   runtimePrompts{r},
		Skills:    runtimeSkills{r},
		Sections:  runtimeSections{r},
		Commands:  runtimeCommands{r},
		Tools:     registry,
		Shell:     r.shell,
		Context:   ctx,
		Cancel:    cancel,
		Tx:        tx,
		Done:      done,

		PersistGate:  gate,
		Hooks:        hookEngine,
		SessionStart: sessionStart,
		Live:         func(m []inference.LlmMessage) { r.setLiveConversation(req.SessionID, m) },
		ContextChoice: func() (int64, float64) {
			if providerName == "" || modelName == "" {
				return 0, 0
			}
			view, err := r.CompactionGetForSession(providerName, modelName, req.SessionID, req.Cwd)
			if err != nil {
				return 0, 0
			}
			return view.Window, view.Percent
		},
		Gate: &permission.Gate{
			Workspace: workspace,
			SessionID: req.SessionID,
			Broker:    r.broker,
			MCP:       registry.MCPInfo,
		},
	}, req)
	if err != nil {
		return agent.ChatOutcome{}, err
	}
	// The session remembers the turn's explicit provider/model choice,
	// so reopening it restores the last-used model instead of the
	// creation-time default. The write-back goes through UpdateMeta's
	// atomic read-modify-write: runTurn's sess copy predates the turn's
	// own toolset seeding, and a blind SaveMeta would clobber it.
	// Best-effort: a meta write never fails a turn that built fine.
	_ = r.transcripts.UpdateMeta(req.Cwd, req.SessionID, func(m *transcript.Meta) error {
		changed := false
		if p := strings.TrimSpace(derefString(req.Provider)); p != "" {
			if m.Provider == nil || *m.Provider != p {
				m.Provider = &p
				changed = true
			}
		}
		if v := strings.TrimSpace(derefString(req.Model)); v != "" {
			if m.Model == nil || *m.Model != v {
				m.Model = &v
				changed = true
			}
		}
		if !changed {
			return errMetaUnchanged
		}
		return nil
	})
	defer r.setLiveConversation(req.SessionID, nil)
	outcome, err := built.Run()
	if err != nil {
		r.emitDone(tx, req.SessionID, false, agent.NewApiError("internal", err.Error()))
		return agent.ChatOutcome{}, err
	}
	r.emitDone(tx, outcome.SessionID, outcome.Stopped, nil)
	return outcome, nil
}

func (r *AgentRuntime) emitDone(tx chan<- agent.ChatChunk, sessionID string, stopped bool, apiErr *agent.ApiError) {
	select {
	case tx <- agent.ChatChunk{SessionID: sessionID, Done: true, Stopped: stopped, Error: apiErr}:
	default:
	}
}

// StopIn stops the session's running turn and drops its queued ones.
// An empty session id stops every session in cwd (all when cwd is empty).
// A stopped parent's children stop with it, without reporting back.
func (r *AgentRuntime) StopIn(sessionID, cwd string) bool {
	if sessionID != "" {
		r.subagents.stopChildren(sessionID)
	} else {
		for _, t := range r.hub.List() {
			if cwd == "" || t.Cwd == cwd {
				r.subagents.stopChildren(t.SessionID)
			}
		}
	}
	return r.hub.StopSession(sessionID, cwd)
}

// AnswerAsk delivers the user's answers to a blocked ask call. Unknown
// calls are an error so the UI can report that the turn already moved on.
// The answered turn continues on its own: the answers come back as the
// ask tool result and the loop keeps going.
func (r *AgentRuntime) AnswerAsk(sessionID, callID string, answers []tools.AskAnswer) (bool, error) {
	if r.ask == nil {
		return false, fmt.Errorf("ask tool is not available")
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(callID) == "" {
		return false, fmt.Errorf("session id and call id are required")
	}
	if err := r.ask.Resolve(sessionID, callID, answers); err != nil {
		return false, err
	}
	return true, nil
}

// AnswerApproval resolves a pending permission prompt with "once",
// "session", "folder", "global" or "deny". The gated turn continues on its own.
func (r *AgentRuntime) AnswerApproval(sessionID, callID, decision string) (bool, error) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(callID) == "" {
		return false, fmt.Errorf("session id and call id are required")
	}
	if err := r.broker.Resolve(sessionID, callID, decision); err != nil {
		return false, err
	}
	return true, nil
}

// CancelAsk drops a blocked ask call and stops its turn.
func (r *AgentRuntime) CancelAsk(sessionID, callID string) bool {
	if r.ask == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(callID) == "" {
		return false
	}
	if !r.ask.Cancel(sessionID, callID) {
		return false
	}
	r.hub.StopRunning(sessionID)
	return true
}

// updateSettings rewrites settings.json through edit, keeping keys this
// build does not know. Writes are atomic and serialized.
func (r *AgentRuntime) updateSettings(edit func(*Settings)) error {
	r.settingsMu.Lock()
	defer r.settingsMu.Unlock()
	raw := map[string]json.RawMessage{}
	var s Settings
	data, err := os.ReadFile(r.settingsPath())
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("settings.json is not valid JSON: %w", err)
		}
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("settings.json: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	edit(&s)
	known := map[string]json.RawMessage{}
	b, _ := json.Marshal(s)
	_ = json.Unmarshal(b, &known)
	st := reflect.TypeOf(s)
	for i := 0; i < st.NumField(); i++ {
		delete(raw, strings.Split(st.Field(i).Tag.Get("json"), ",")[0])
	}
	for k, v := range known {
		raw[k] = v
	}
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.settingsPath()), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(r.settingsPath(), append(out, '\n'))
}
