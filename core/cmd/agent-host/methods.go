package main

import (
	"context"
	"strings"

	"github.com/Ady-JK/paladin/core/internal/config"
	"github.com/Ady-JK/paladin/core/internal/harness"
	"github.com/Ady-JK/paladin/core/internal/procstat"
	"github.com/Ady-JK/paladin/core/internal/runtime"
	"github.com/Ady-JK/paladin/core/internal/tools"
)

// handler answers one request; a non-nil error becomes an error response.
type handler func(rt *runtime.AgentRuntime, a args) (any, error)

// rpcMethod keeps execution and stop policy with the handler it describes.
type rpcMethod struct {
	class      runClass
	startsTurn bool
	handle     handler
}

// newMethods binds one host's terminal capability to its RPC registry.
// desktop-app/PROTOCOL.md documents every entry (a test keeps them in sync).
func newMethods(terminals *terminalHub) map[string]rpcMethod {
	return map[string]rpcMethod{
		"terminalStart": {class: runSession, handle: func(_ *runtime.AgentRuntime, a args) (any, error) {
			cols, rows := a.num("cols", 80), a.num("rows", 24)
			if cols < 1 || cols > 1000 || rows < 1 || rows > 1000 {
				return nil, tools.ArgsError("invalid terminal size")
			}
			return terminals.start(a.str("sessionId"), a.str("cwd"), uint16(cols), uint16(rows))
		}},
		"terminalWrite": {class: runInline, handle: func(_ *runtime.AgentRuntime, a args) (any, error) {
			return true, terminals.write(a.str("sessionId"), a.str("terminalId"), a.str("data"))
		}},
		"terminalResize": {class: runInline, handle: func(_ *runtime.AgentRuntime, a args) (any, error) {
			cols, rows := a.num("cols", 0), a.num("rows", 0)
			if cols < 1 || cols > 1000 || rows < 1 || rows > 1000 {
				return nil, tools.ArgsError("invalid terminal size")
			}
			return true, terminals.resize(a.str("sessionId"), a.str("terminalId"), uint16(cols), uint16(rows))
		}},
		"terminalClose": {class: runInline, handle: func(_ *runtime.AgentRuntime, a args) (any, error) {
			return true, terminals.close(a.str("sessionId"), a.str("terminalId"))
		}},
		"browserReply": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var reply tools.BrowserReply
			if err := a.decode(&reply); err != nil {
				return nil, err
			}
			return rt.BrowserReply(reply), nil
		}},
		"ping": {class: runInline, handle: func(*runtime.AgentRuntime, args) (any, error) {
			return map[string]bool{"ok": true}, nil
		}},

		// Providers
		"listProviders": {class: runRead, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.ListProviders(), nil
		}},
		"copilotSignInStart": {class: runLong, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.StartCopilotSignIn()
		}},
		"copilotSignInPoll": {class: runLong, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.PollCopilotSignIn()
		}},
		"copilotSignInCancel": {class: runLong, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			rt.CancelCopilotSignIn()
			return true, nil
		}},
		"refreshProviders": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			// {name} refreshes one provider synchronously; no name starts
			// the background refresh-all. Both are user-initiated only.
			if name := strings.TrimSpace(a.str("name")); name != "" {
				return rt.RefreshProvider(name)
			}
			return rt.RefreshProviders(), nil
		}},
		"setDefaultProvider": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SetDefaultProvider(a.str("name"))
		}},
		"addProvider": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var input config.ProviderInput
			if err := a.decode(&input); err != nil {
				return nil, err
			}
			return rt.AddProvider(input)
		}},
		"updateProvider": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var input config.ProviderInput
			if err := a.decode(&input); err != nil {
				return nil, err
			}
			return rt.UpdateProvider(input)
		}},

		// Workspace and files
		"getWorkspace": {class: runInline, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.GetWorkspace(), nil
		}},
		"setWorkspace": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SetWorkspace(a.str("path"))
		}},
		"resolveWorkspace": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			if cwd := strings.TrimSpace(a.str("cwd")); cwd != "" {
				return cwd, nil
			}
			return rt.FsHome(), nil
		}},
		"fsHome": {class: runInline, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.FsHome(), nil
		}},
		"fsList": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.FsList(a.str("path"))
		}},
		"ideList":                {class: runRead, handle: rpcIDEList},
		"ideSearch":              {class: runRead, handle: rpcIDESearch},
		"ideDiagnose":            {class: runLong, handle: rpcIDEDiagnose},
		"ideLayoutGet":           {class: runRead, handle: rpcIDELayoutGet},
		"ideLayoutSet":           {class: runGlobal, handle: rpcIDELayoutSet},
		"ideExplorerSettingsGet": {class: runRead, handle: rpcIDEExplorerSettingsGet},
		"ideExplorerSettingsSet": {class: runGlobal, handle: rpcIDEExplorerSettingsSet},
		"ideReadFile":            {class: runRead, handle: rpcIDEReadFile},
		"ideFileStatuses":        {class: runRead, handle: rpcIDEFileStatuses},
		"ideSaveFile":            {class: runGlobal, handle: rpcIDESaveFile},
		"fileComplete": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.FileComplete(a.str("query"), a.str("cwd"), a.num("limit", 20))
		}},
		"gitInfo": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.GitInfo(a.str("cwd")), nil
		}},

		// System prompt
		"getPrompt": {class: runRead, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.GetPrompt(), nil
		}},
		"suggestPrompt": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SuggestPrompt(a.str("systemPrompt"), a.str("instruction"), a.str("provider"), a.str("model"))
		}},
		"setPrompt": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SetPrompt(a.str("systemPrompt"))
		}},
		"resetPrompt": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.ResetPrompt()
		}},

		// Skills, commands and memory
		"listSkills": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ListSkills(a.str("cwd")), nil
		}},
		"listCommands": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ListCommands(a.str("cwd")), nil
		}},
		"memoryGet": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.MemoryGet(a.str("target"), a.str("cwd"))
		}},
		"memorySet": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var p struct {
				Target  string   `json:"target"`
				Cwd     string   `json:"cwd"`
				Entries []string `json:"entries"`
			}
			if err := a.decode(&p); err != nil {
				return nil, err
			}
			return rt.MemorySet(p.Target, p.Cwd, p.Entries)
		}},
		"memoryProjects": {class: runRead, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.MemoryProjects(), nil
		}},
		"memoryRefreshSnapshot": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return true, rt.RefreshMemorySnapshot(a.str("sessionId"), a.str("cwd"))
		}},
		"memorySnapshotStatus": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.MemorySnapshotStatus(a.str("sessionId"), a.str("cwd"))
		}},
		"memoryConfig": {class: runRead, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.MemoryConfig(), nil
		}},
		"contextSources": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ContextSources(a.str("cwd")), nil
		}},

		// Claude Code harness (Go-native stream-json transport).
		"claudeStatus": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ClaudeStatus(a.flag("deep")), nil
		}},
		"claudeCommands": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ClaudeCommands(a.str("cwd"))
		}},
		"importClaudeSession": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ImportClaudeSession(a.str("threadId"), a.str("cwd"))
		}},
		"startClaudeDiscovery": {class: runInline, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			rt.StartClaudeDiscovery()
			return true, nil
		}},
		// Codex harness
		"codexStatus": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CodexStatus(a.flag("deep")), nil
		}},

		"codexThreads": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CodexThreads(runtime.CodexThreadQuery{Cwd: a.str("cwd"), Search: a.str("search"), Cursor: a.str("cursor")})
		}},
		"deleteCodexThread": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return nil, rt.DeleteCodexThread(a.str("threadId"))
		}},
		"codexSkills": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CodexSkills(a.str("cwd"))
		}},
		"importCodexThread": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ImportCodexThread(a.str("threadId"), a.str("cwd"))
		}},

		// Sessions
		"openSession": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.OpenSessionWith(a.str("sessionId"), a.str("cwd"), a.openOpts())
		}},
		"listSessions": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ListSessions(a.str("cwd"), a.num("limit", 100))
		}},
		"sessionHistory": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionHistory(a.str("sessionId"), a.str("cwd"))
		}},
		"sessionHistoryPage": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionHistoryPage(a.str("sessionId"), a.str("cwd"), a.num("limit", runtime.HistoryLimit), a.num("before", 0))
		}},
		"sessionImages": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionImages(a.str("sessionId"), a.str("cwd"))
		}},
		"saveAttachment": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SaveAttachment(a.str("sessionId"), a.str("cwd"), a.str("name"), a.str("data"))
		}},
		"saveTaggedImage": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SaveTaggedImage(a.str("sessionId"), a.str("cwd"), a.str("path"))
		}},
		"sessionImage": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionImage(a.str("sessionId"), a.str("cwd"), a.str("path"))
		}},
		"sessionTodos": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionTodos(a.str("sessionId"), a.str("cwd"))
		}},
		"sessionUsage": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionUsage(a.str("sessionId"), a.str("cwd"))
		}},
		"budgetGet": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.BudgetGet(a.str("cwd"), a.str("sessionId"))
		}},
		"budgetSet": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var p struct {
				Scope     string   `json:"scope"`
				Cwd       string   `json:"cwd"`
				SessionID string   `json:"sessionId"`
				BudgetUsd *float64 `json:"budgetUsd"`
			}
			if err := a.decode(&p); err != nil {
				return nil, err
			}
			return rt.BudgetSet(p.Scope, p.Cwd, p.SessionID, p.BudgetUsd)
		}},
		"compactionGet": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CompactionGetForSession(a.str("provider"), a.str("model"), a.str("sessionId"), a.str("cwd"))
		}},
		"compactionSet": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var p struct {
				Provider  string  `json:"provider"`
				Model     string  `json:"model"`
				Percent   float64 `json:"percent"`
				Window    *int64  `json:"window"`
				SessionID string  `json:"sessionId"`
				Cwd       string  `json:"cwd"`
			}
			if err := a.decode(&p); err != nil {
				return nil, err
			}
			return rt.CompactionSetForSession(p.Provider, p.Model, p.Percent, p.Window, p.SessionID, p.Cwd)
		}},
		"thinkingGet": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ThinkingGet(a.str("provider"), a.str("model"))
		}},
		"thinkingSet": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ThinkingSet(a.str("provider"), a.str("model"), a.str("level"))
		}},
		"overallUsage": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.OverallUsage(a.str("cwd"), a.num("limit", 50))
		}},
		"renameSession": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return true, rt.RenameSession(a.str("sessionId"), a.str("cwd"), a.str("title"))
		}},
		"forkSession": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ForkSessionWith(a.str("sessionId"), a.str("cwd"), a.openOpts())
		}},
		"deleteSession": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.DeleteSessionWith(a.str("sessionId"), a.str("cwd"), a.flag("discardWorktree"))
		}},

		// Undo and worktrees
		"revertPreview": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.RevertPreview(a.str("sessionId"), a.str("cwd"), a.num("index", -1))
		}},
		"sessionChanges": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionChanges(a.str("sessionId"), a.str("cwd"))
		}},
		// Each linked harness reads its own saved history without starting inference.
		"syncSession": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SyncSession(a.str("sessionId"), a.str("cwd"))
		}},
		"startCodexDiscovery": {class: runInline, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			rt.StartCodexDiscovery()
			return true, nil
		}},
		"sessionDiff": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SessionDiff(a.str("sessionId"), a.str("cwd"), a.num("turn", -1), a.str("path"))
		}},
		"fileExcerpt": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.FileExcerpt(a.str("sessionId"), a.str("cwd"), a.str("path"), a.num("start", 1), a.num("end", 0))
		}},
		"filePreview": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.FilePreview(a.str("cwd"), a.str("path"))
		}},
		"revertSession": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.RevertSessionChecked(a.str("sessionId"), a.str("cwd"), a.num("index", -1), a.str("version"))
		}},
		"revertKillJobs": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.RevertKillJobs(a.str("sessionId"), a.str("cwd"))
		}},
		"recoveryAvailable": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.RecoveryAvailable(a.str("sessionId"), a.str("cwd"))
		}},
		"recoveryPreview": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.RecoveryPreview(a.str("sessionId"), a.str("cwd"))
		}},
		"recoverLatest": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.RecoverLatestChecked(a.str("sessionId"), a.str("cwd"), a.str("version"))
		}},
		"worktreeStatus": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.WorktreeStatus(a.str("sessionId"), a.str("cwd"))
		}},
		"worktreeMerge": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.WorktreeMerge(a.str("sessionId"), a.str("cwd"), a.str("message"))
		}},

		// Turns
		"submitChat": {class: runSession, startsTurn: true, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			p, err := a.chat()
			if err != nil {
				return nil, err
			}
			info, _, err := rt.SubmitTurn(p.request(), runtime.SubmitOpts{Display: p.Display})
			return info, err
		}},
		"steerChat": {class: runSession, startsTurn: true, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.SteerTurn(a.str("sessionId"), a.str("message"), a.str("display"))
		}},
		"turns": {class: runInline, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.Turns(), nil
		}},
		"attach": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.Attach(a.str("sessionId"), a.str("cwd"), a.num("limit", 0))
		}},
		"cancelTurn": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CancelTurn(a.str("turnId")), nil
		}},
		"stopChat": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.StopIn(a.str("sessionId"), a.str("cwd")), nil
		}},
		"resources": {class: runRead, handle: func(*runtime.AgentRuntime, args) (any, error) {
			// CPU/RSS of the core plus each session's shell process trees.
			return procstat.Default.Snapshot(), nil
		}},
		"runningJobs": {class: runInline, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) {
			return rt.RunningJobs(), nil
		}},
		"killJob": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.KillJob(a.str("id"))
		}},

		// Blocking tools: ask and approvals
		"answerAsk": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var p struct {
				SessionID string            `json:"sessionId"`
				CallID    string            `json:"callId"`
				Answers   []tools.AskAnswer `json:"answers"`
			}
			if err := a.decode(&p); err != nil {
				return nil, err
			}
			return rt.AnswerAsk(p.SessionID, p.CallID, p.Answers)
		}},
		// A question an agent (Codex) asked without stopping its work. The answer is a
		// message in the agent's own reply format: it steers the running turn, or
		// begins one. The params are submitChat's, so the turn keeps the composer's settings.
		"answerQuestion": {class: runSession, startsTurn: true, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var p struct {
				ChatParams
				CallID  string           `json:"callId"`
				Answers []harness.Answer `json:"answers"`
			}
			if err := a.decode(&p); err != nil {
				return nil, err
			}
			return rt.AnswerQuestion(p.request(), p.CallID, p.Answers)
		}},
		"cancelAsk": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CancelAsk(a.str("sessionId"), a.str("callId")), nil
		}},
		"answerApproval": {class: runInline, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.AnswerApproval(a.str("sessionId"), a.str("callId"), a.str("decision"))
		}},
		// Full access always; kept so older clients still get an answer. No rules exist.
		"permissionsGet": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.PermissionsGet(a.str("cwd"), a.str("sessionId"))
		}},
		"permissionsSet": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.PermissionsSet(a.str("scope"), a.str("cwd"))
		}},

		// Subagents
		"listAgents": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ListAgents(a.str("sessionId"))
		}},
		"interruptAgent": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.InterruptAgent(a.str("sessionId"), a.str("agentId"))
		}},

		// Side questions (/btw) run on the long pool.
		"sideQuestion": {class: runLong, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var req runtime.SideQuestionRequest
			if err := a.decode(&req); err != nil {
				return nil, err
			}
			return rt.SideQuestion(context.Background(), req)
		}},
		"listSideChats": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ListSideChats(a.str("sessionId"), a.str("cwd"))
		}},
		"loadSideChat": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.LoadSideChat(a.str("sessionId"), a.str("cwd"), a.str("chatId"))
		}},
		"deleteSideChat": {class: runSession, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return nil, rt.DeleteSideChat(a.str("sessionId"), a.str("cwd"), a.str("chatId"))
		}},

		// Hooks
		"hooksList": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.HooksList(a.str("cwd")), nil
		}},
		"hooksSetConfig": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.HooksSetConfig(a.str("scope"), a.str("cwd"), a.str("text"))
		}},
		"hooksTrust": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.HooksTrust(a.str("cwd"), a.str("path"), a.flag("trust"), a.str("fingerprint"))
		}},
		"hooksToggle": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.HooksToggle(a.str("cwd"), a.str("key"), a.flag("enabled"))
		}},

		// MCP servers
		"mcpList":       {class: runRead, handle: rpcMCPList},
		"mcpConfig":     {class: runRead, handle: rpcMCPConfig},
		"mcpSetConfig":  {class: runGlobal, handle: rpcMCPSetConfig},
		"mcpSetEnabled": {class: runGlobal, handle: rpcMCPSetEnabled},
		"mcpRestart":    {class: runGlobal, handle: rpcMCPRestart},
		"mcpRemove":     {class: runGlobal, handle: rpcMCPRemove},
		"mcpTrust":      {class: runGlobal, handle: rpcMCPTrust},
		"mcpParse":      {class: runRead, handle: rpcMCPParse},
		"mcpAdd":        {class: runGlobal, handle: rpcMCPAdd},

		// Tool switches
		"toolsList": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ToolsList(a.str("cwd"), a.str("sessionId"))
		}},
		"toolsSet": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var p struct {
				Scope     string   `json:"scope"`
				Cwd       string   `json:"cwd"`
				SessionID string   `json:"sessionId"`
				Names     []string `json:"names"`
				Enabled   *bool    `json:"enabled"`
			}
			if err := a.decode(&p); err != nil {
				return nil, err
			}
			return rt.ToolsSet(p.Scope, p.Cwd, p.SessionID, p.Names, p.Enabled)
		}},
		"customList": {class: runRead, handle: func(rt *runtime.AgentRuntime, _ args) (any, error) { return rt.CustomList(), nil }},
		"customGet": {class: runRead, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CustomGet(a.str("id"))
		}},
		"customSet": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CustomSet(a.str("id"), a.str("text"))
		}},
		"customReset": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.CustomReset(a.str("id"))
		}},
		"skillEnabledSet": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return true, rt.SkillEnabledSet(a.str("name"), a.flag("enabled"))
		}},
		"toolBehaviorSet": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			return rt.ToolBehaviorSet(a.str("key"), a.flag("enabled"), a.str("cwd"), a.str("sessionId"))
		}},
		"toolsAccept": {class: runGlobal, handle: func(rt *runtime.AgentRuntime, a args) (any, error) {
			var p struct {
				Cwd       string   `json:"cwd"`
				SessionID string   `json:"sessionId"`
				Names     []string `json:"names"`
			}
			if err := a.decode(&p); err != nil {
				return nil, err
			}
			return rt.ToolsAccept(p.Cwd, p.SessionID, p.Names)
		}},
	}
}
