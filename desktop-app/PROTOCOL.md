# Paladin JSONL protocol (Electron main <-> agent-host sidecar)

`agent-host` is a Go executable built from `core/cmd/agent-host`.
Electron main spawns it with piped stdio:

The same process can run headlessly from any JSONL client. In remote mode
Electron carries these streams over `ssh -T` to an `agent-host` process on the
remote machine; no protocol method or TCP listener changes. SSH uses batch
authentication and strict host-key checking.
separate setup command, not a JSONL method.

- stdin: requests, one JSON object per line
- stdout: responses + stream events, one JSON object per line
- stderr: logs (never JSONL)

`main` constructs one host registry with `newMethods` in
`core/cmd/agent-host/methods.go`, binding terminal methods to that host's hub.
Each registration keeps its handler, execution class and turn-start stop policy
together; dispatch receives this registry explicitly. The ten IDE handlers delegate
through `methods_ide.go`, which owns their existing JSON decoding and argument
forwarding; workspace/file policy remains in the runtime.

## Requests (stdin)

```json
{"id": 1, "method": "listProviders", "params": {}}
{"id": "s2", "method": "submitChat", "params": {
  "sessionId": "", "message": "hi", "cwd": "/tmp/proj",
  "provider": null, "model": null, "systemPrompt": null, "resume": false}}
```

| method | params | result |
|---|---|---|
| `ping` | `{}` | `{"ok":true}` |
| `browserReply` | `{id,ok,result?,imageBase64?,fileBase64?,fileName?,error?}` | `bool`: resolves a pending `browser` tool call. The host emits `browser/request` with the same id; Electron runs Playwright and returns the result. Screenshot bytes are bounded and saved in the session before the model sees them. `open` takes local apps and http(s) sites (opening adds a site to the session navigation scope); a result may carry `blocked_navigation` when the page tried to leave the session's sites |
| `ideReadFile` | `{cwd,path}` | `{path,content,version}`: reads a workspace text file up to 2 MiB |
| `ideFileStatuses` | `{cwd,files:[{path,version}]}` | File change states for up to 128 open files, with bounded metadata caching |
| `ideSaveFile` | `{cwd,path,content,version}` | `{path,content,version}`: checks the version read before atomically saving |
| `ideList` | `{cwd,path,hideIgnored,hideDotFolders}` | `FsList`: lists one workspace folder with the requested Explorer filters |
| `ideSearch` | `{cwd,query}` | `{hits,truncated}`: searches literal text in workspace files, bounded to 200 matches |
| `ideDiagnose` | `{cwd,path,content}` | `{state,server?,diagnostics,errors}`: checks an editor buffer using an isolated language server, without saving it |
| `ideLayoutGet` | `{cwd}` | Workspace IDE layout and recoverable drafts, or `null` |
| `ideLayoutSet` | `{cwd,layout}` | Saves an owner-only workspace IDE layout, up to 8 MiB |
| `ideExplorerSettingsGet` | `{cwd}` | `{hideIgnored,hideDotFolders}`: reads per-workspace Explorer settings |
| `ideExplorerSettingsSet` | `{cwd,hideIgnored,hideDotFolders}` | `true`: saves per-workspace Explorer settings under `.config/paladin` |
| `terminalStart` | `{sessionId,cwd,cols,rows}` | `terminalId`: starts an unsandboxed interactive PTY in the workspace; the UI uses an independent workspace owner for IDE terminals and when no chat exists, and output arrives as `terminal/data` events with base64 `data` |
| `terminalWrite` | `{sessionId,terminalId,data}` | `bool`: sends UTF-8 or control characters to that PTY |
| `terminalResize` | `{sessionId,terminalId,cols,rows}` | `bool`: resizes that PTY |
| `terminalClose` | `{sessionId,terminalId}` | `bool`: stops that PTY |
| `listProviders` | `{}` | `ProviderInfo[]` (`name,apiType,apiUrl,model,models,default,hasKey,meta?`); `meta` is each listed model's catalog metadata, published by providers that describe their models (OpenCode Go and GitHub Copilot): `contextWindow,maxInput,maxOutput,protocol,thinkingLevels,thinkingKnown,supportsImages,imagesKnown,priceInput,priceOutput,priceCacheRead,priceCacheWrite`, with prices in USD per 1M tokens. `supportsImages`/`imagesKnown` say whether the model accepts image inputs (`imagesKnown` makes it authoritative; a model the listing did not describe stays permissive). Optional `pricing` has `source`, `fetchedAt` (Unix seconds), and `tiers[]` with `aboveInputTokens`, `input`, `output`, `cacheRead`, and `cacheWrite`; omitted rates are unknown. Copilot prices are published estimates, not account charges, and retained prices retain their original timestamp. Models the listing said nothing about are absent |
| `copilotSignInStart` | `{}` | Starts GitHub device sign-in and returns `{userCode,interval,expiresIn}`; the device secret stays in the sidecar |
| `copilotSignInPoll` | `{}` | Polls the pending GitHub sign-in; returns `pending` or `connected` and stores the token in the key store |
| `copilotSignInCancel` | `{}` | Discards the pending sign-in device code |
| `refreshProviders` | `{name?}` | no name: `bool` (background refresh-all started); `{name}`: `RefreshResult` (`name,count,models,error?,warning?`) for that provider only. The desktop automatically calls this for the default provider on startup, after changing the default or its connection, and when its cached catalog expires. A refresh also stores the listing's per-model metadata, which then drives that model's wire protocol, thinking levels and context window |
| `setDefaultProvider` | `{name}` | `ProviderInfo[]` |
| `addProvider` | `{name,apiUrl,apiKey,apiType}` | `ProviderInfo` |
| `updateProvider` | `{name,apiUrl,apiKey,apiType}` | `ProviderInfo` |
| `getWorkspace` | `{}` | `string` |
| `setWorkspace` | `{path}` | `string` |
| `resolveWorkspace` | `{cwd}` | `string` |
| `fsHome` | `{}` | `string` |
| `fsList` | `{path?}` | `FsList` |
| `fileComplete` | `{query,cwd?,limit?}` | `FileEntry[]` (`path` chat path, `resolvedPath` OS-absolute path to insert, `outside`, `isDir`; gitignored paths never suggested; `../` completes from the workspace parent) |
| `claudeStatus` | `{deep?}` | `{installed,version?,loggedIn,account?,models:[{id,displayName,description?,efforts[],isDefault}],permissions[],error?}`. Without `deep`, checks installation only; `deep:true` reads CLI auth status and initializes a no-inference process to query Claude's actual model catalog. The deep result is cached: once read it answers at once, and a result older than a minute is refreshed in the background. |
| `claudeCommands` | `{cwd}` | `[{name,description,argumentHint?}]`: Claude Code's built-in and workspace commands/skills for slash completion. No model turn is started. The list is cached per folder and refreshed in the background, so only the first call for a folder launches the CLI. |
| `importClaudeSession` | `{threadId,cwd?}` | `Session`: links an existing Claude Code UUID, imports its transcript, and resumes it on the next message. `cwd` is a fallback for a missing original folder. |
| `startClaudeDiscovery` | `{}` | `true` immediately: starts a single background indexer for local Claude project transcripts. Saved sessions appear in the sidebar without inference; deleted links remain hidden. |
| `codexStatus` | `{deep?}` | `{installed,version?,loggedIn,account?,models:[{id,displayName,description?,defaultEffort?,efforts[],isDefault}],permissions[],error?}`: whether the OpenAI Codex CLI can run Codex sessions (see Codex sessions). Without `deep` only checks that the CLI is installed (no process starts); `deep:true` starts `codex app-server`, reads the account and lists the visible models |
| `codexThreads` | `{cwd?,search?,cursor?}` | `{threads:[{id,title,preview,cwd,model?,source?,updatedAt,sessionId?}],next?}`: the threads Codex has saved from any client (its CLI, editor extension, another app), most recently updated first. `cwd` keeps one folder's, `search` filters by title, `next` is the cursor of the next page. `sessionId` names the Paladin session that already holds the thread |
| `deleteCodexThread` | `{threadId}` | Deletes the saved Codex thread; threads linked to a Paladin session are refused. |
| `importCodexThread` | `{threadId,cwd?}` | `Session`: opens a saved Codex thread as a Codex session. Its history is brought in (messages, commands and file changes as the usual cards) and the next message continues the very thread. A thread already imported opens its session. `cwd` is the folder to use when the thread's own is gone. A thread open in another Codex window cannot be resumed until it is closed there |
| `codexSkills` | `{cwd}` | `[{name,title?,description?,scope?}]`: the enabled skills Codex has for the folder (the user's, the repo's and Codex's own), for the composer's `$` menu. A message that names one as `$name` goes to Codex as typed, with the skill attached as Codex's structured skill item |
| `openSession` | `{sessionId?,cwd?,worktree?,name?,harness?,model?}` | `Session` (`sessionId,cwd,provider,model,harness?,revert?,worktree?,subagent?`; `harness:"codex"` on a new session makes Codex run its turns, with `model` a Codex model id (see Codex sessions); `subagent` is set for a subagent session, with its live `status`, see Subagents); opening an existing linked session answers from the history on disk at once: what an external client (Codex, Claude Code) wrote since is read afterwards, and a change is announced with `session/refresh`; `worktree:true` creates the session in a new git worktree of `cwd`'s repo on branch `paladin/<name>` (see Undo and worktrees) |
| `listSessions` | `{cwd?,limit?}` | `SessionInfo[]` (with `harness?` on a Codex session), newest first; only the `limit` newest sessions' transcripts are read. A session that cannot be read is still listed with `damaged` (the reason) so it can be deleted; its `cwd` may be empty (see Transcript format) |
| `sessionHistory` | `{sessionId,cwd?}` | `HistoryMessage[]` (the whole transcript; the renderer paints a page instead) |
| `sessionHistoryPage` | `{sessionId,cwd?,limit?,before?}` | `HistoryPage` (`messages`, `start`, `hasMore`, `total`); `before` is the row ordinal to end at (`0` = newest), so appending a turn never shifts an older page. `limit` defaults to 120. The renderer uses this for the initial paint and for "load earlier" |
| `syncSession` | `{sessionId,cwd?}` | `boolean`: whether linked external-agent history changed. Reads Codex's saved turns or Claude Code's project transcript files without starting inference; skips a session while Paladin is running its turn. Claude also leaves a live CLI's transcript ownership intact and skips reverted history. The renderer checks the visible Codex session periodically and when the window gains focus. Opening a linked session schedules a background refresh; a Codex session's next turn also refreshes its history. |
| `startCodexDiscovery` | `{}` | `true` immediately: schedules one background worker per host. The renderer calls it on launch and host restart. Active saved Codex threads appear in the normal session list automatically; metadata is discovered before histories are hydrated, one session at a time. Scans repeat every minute. Deleted Paladin links stay hidden from discovery until explicitly imported again. No agent turn is started. |
| `sessionImages` | `{sessionId,cwd?}` | `ImagesView` (`latestUser`, `images[]` of `{index,role,path,name?}`): just the image rows, so a finished turn does not re-download the transcript to find a screenshot |
| `saveAttachment` | `{sessionId,cwd?,name,data}` (base64, up to 10 MiB decoded) | Session-owned attachment reference |
| `saveTaggedImage` | `{sessionId,cwd?,path}` | Copies a user-selected absolute image path (up to 4 MiB) into the session; returns its attachment reference, or null for a non-image |
| `sessionImage` | `{sessionId,cwd?,path}` (path must occur in session history or a completed live Codex image generation) | Validated image data URL; completed Codex `image_generation` results may reference their external `saved_path` |
| `sessionTodos` | `{sessionId,cwd?}` | `TodoEntry[]` (`content,status`): the agent's todo list for the panel above the composer; empty before it plans |
| `sessionUsage` | `{sessionId,cwd?}` | `SessionUsage` (`sessionId,model,contextWindow,contextKnown,calls,promptTokens,completionTokens,reasoningTokens,cacheReadTokens,cacheWriteTokens,cacheHitSum?,cacheHitCalls?,totalTokens,lastInputTokens,contextTokens?,cost,listCost,hasCost,costEstimated?,trackedSpend?,unpricedCalls?,fillPercent?` + per-model `models[]` + per-day `daily[]`; `trackedSpend` combines reported charges with estimated prices; `unpricedCalls` marks an incomplete total. `promptTokens` is a call's whole input, cache reads and writes included, whatever the provider's own convention (Anthropic's `input_tokens` leaves them out; the core adds them back), so `totalTokens` is prompt plus completion and the uncached input is `promptTokens - cacheReadTokens - cacheWriteTokens`. The cache hit rate is `cacheHitSum / cacheHitCalls`: each call that reported its cache adds its own share (cache-read tokens over that call's prompt, 0..1), so every call weighs the same; absent `cacheHitCalls` means no call reported a cache. `fillPercent` is the last call's input tokens over the window, omitted when the model's window is unknown. A Codex session reports its own context: `contextTokens` is what Codex says the conversation holds (its newest response's total), `contextWindow` is the window Codex runs the model with, and `fillPercent` is the one over the other; before Codex has reported a window the model's last reported one is used, else none; a Codex session also carries `limits:[{label,usedPercent,resetsAt?}]`, the plan's usage windows ("Session" for the five hours, "Weekly", "Monthly"), read from `account/rateLimits/read` at the end of each turn and at most once a minute otherwise, absent when the account has none) |
| `budgetGet` | `{sessionId?,cwd?}` | `BudgetView` (`defaultUsd,sessionUsd,effectiveUsd,spentUsd,hasCost,calls`); `calls` counts model calls that reported usage, so `hasCost:false` with `calls>0` means the provider sends no cost; `sessionUsd` is `null` when the session inherits the default; `effectiveUsd` `0` means no limit. Without `sessionId` only the default is reported |
| `budgetSet` | `{scope,sessionId?,cwd?,budgetUsd}` | `BudgetView`; `scope` `global` (default in `config/settings.json` as `defaultBudgetUsd`) or `session` (session meta); `budgetUsd` a non-negative USD amount, `0` for a session turns the limit off, `null` clears it (inherit) |
| `compactionGet` | `{provider,model,sessionId?,cwd?}` | `{provider,model,window,totalWindow?,known,percent,options?}` with the input limit, and an assumed 200k window when unknown; defaults to 90%. |
| `compactionSet` | `{provider,model,percent,window?,sessionId?,cwd?}` | Same view after saving a per-provider/model threshold (1% to 100%); a running turn applies changes at its next round. `window` selects a provider-advertised input limit. With `sessionId` the choice is stored in that session; otherwise it changes the app default. |
| `thinkingGet` | `{provider?,model?}` | `ThinkingView` (`provider,model,levels,level`); `levels` are the thinking (reasoning effort) levels the model accepts, weakest first, from `none,minimal,low,medium,high,xhigh,max` — empty when the model has no adjustable thinking; `level` `""` means the provider default (nothing is sent). Empty `provider`/`model` resolve to the default ones. The provider's own catalog metadata decides the levels when it published them (OpenCode Go), else the model's name does; the levels are only offered for the chat-completions and responses dialects, because the Anthropic and Gemini requests do not carry an effort yet |
| `thinkingSet` | `{provider,model,level}` | `ThinkingView`; stores the level app-wide per model in `config/settings.json` as `thinkingLevels: {provider: {model: level}}`; `""` clears it. A level the model doesn't list is rejected. Applies from the next model call |
| `overallUsage` | `{cwd?,limit?}` | `OverallUsage` (fleet totals + `models[]` heaviest-first + `sessions[]` heaviest-first capped at `limit` + `daily[]` oldest-first) |
| `deleteSession` | `{sessionId,cwd?,discardWorktree?}` | `bool`; a worktree session's worktree is removed with its last session if clean, or always with `discardWorktree:true` |
| `getPrompt` | `{}` | `Prompt` (`systemPrompt` = `config/SYSTEM_PROMPT.md`; a missing/blank file seeds from the built-in default) |
| `suggestPrompt` | `{systemPrompt, instruction, provider?, model?}` | `Prompt` proposal; does not save or start a turn |
| `setPrompt` | `{systemPrompt}` | `Prompt` (blank rejected) |
| `resetPrompt` | `{}` | `Prompt` (file rewritten from the built-in default) |
| `stopChat` | `{sessionId?,cwd?}` | `bool` |
| `listSkills` | `{cwd?}` | `SkillEntry[]` (name, description, source, path; content only at turn time) |
| `listCommands` | `{cwd?}` | `CommandEntry[]` (`name,description,argumentHint?,mode?,tools?,source` builtin/global/workspace, `path?`); `tools` are command-only tools such as `report_findings` |
| `memoryGet` | `{target,cwd?}` | `MemoryView` (`target` user/global/project, `cwd?`, `path`, `entries[]`, `used`, `limit` chars); `project` requires `cwd` |
| `memorySet` | `{target,cwd?,entries[]}` | `MemoryView`; replaces the store (dedupes, masks secret-shaped values, enforces the limit and the threat scan) |
| `memoryProjects` | `{}` | `Project[]` (`cwd,key,entries,used,limit`): folders that have memory |
| `memoryRefreshSnapshot` | `{sessionId,cwd?}` | `bool`: the session's next turn re-reads memory instead of its frozen snapshot |
| `memorySnapshotStatus` | `{sessionId,cwd?}` | `{frozen,stale,changed[]}`: whether the session's frozen memory snapshot is behind the stores on disk (`changed` names the targets) |
| `memoryConfig` | `{}` | `{limits{user,global,project},disabled[],provider,reviewTurns}`: effective `<data>/config/memory.json` |
| `contextSources` | `{cwd?}` | `ContextView` `{cwd,sections[],bytes,files,skills,mcp}`: everything a turn in `cwd` loads into its system prompt without user or agent action. Each `ContextEntry` is `{kind: instructions\|memory\|skills\|mcp, scope, title, path?, detail?, bytes, truncated?, content?}` — project instruction files in prompt order (global `AGENTS.md`, then the `.git` root → `cwd` chain of `AGENTS.override.md`/`AGENTS.md`/`CLAUDE.md`), each enabled memory scope with entries, the skill catalog and the MCP server notes; `content` is the text the prompt carries. `files`, `skills` and `mcp` are the counts the summary line uses |
| `forkSession` | `{sessionId,cwd?,worktree?,name?}` | `SessionInfo` of the copy (title `… (fork)`); `worktree:true` forks into a new worktree, a plain fork stays in the source's folder (and worktree). Every `SessionInfo` carries `forkedFrom` (the source session id) on a fork, so the client can mark it in the sidebar |
| `revertPreview` | `{sessionId,cwd?,index}` | `{index,turns,files[],deleted[],skipped[],snapshots,version?,blockingJobs:[{id,command?,pid?,live?}]}`: what reverting to the user message at transcript `index` would restore, delete, or leave alone; `blockingJobs` lists running commands that stop the revert until they finish or are stopped via `revertKillJobs` |
| `sessionChanges` | `{sessionId,cwd?}` | `{available,turns:[{turn,files:[{path,status}],callIds:[]}],files:[{path,status}]}` from this session's saved turn snapshots, every turn retained |
| `sessionDiff` | `{sessionId,cwd?,turn?,path}` | `{path,patch,truncated}`: unified diff for one changed file; `turn` is a transcript index or omitted for the retained session snapshots |
| `fileExcerpt` | `{sessionId,cwd?,path,start,end}` | `{path,rel,startLine,lines,truncated}`: lines `start`..`end` plus 3 of context (at most 60) of a text file inside the session workspace; used by review findings |
| `filePreview` | `{cwd?,path}` | `{path,rel,kind: text\|image\|binary\|dir\|outside\|missing,lines?,dataUrl?,truncated?}`: the first 4 non-empty lines of a workspace text file, or a small image as a data URL, for the composer's tag cards. A path outside the workspace or a folder yields its kind with no content |
| `revertSession` | `{sessionId,cwd?,index,version?}` | `{index,message,restored[],deleted[],skipped[],failed?[],snapshots}`: saves a per-session recovery snapshot, then restores the folder and rewinds the conversation. `message` is its text for the composer. Fails while a turn runs or when the optional preview version is stale |
| `revertKillJobs` | `{sessionId,cwd?}` | `string[]`: ids of the running jobs stopped so a revert can proceed — live ones through the shell tool (their completion is reported to the agent), orphans an earlier run left behind by killing their process group and finalizing their records |
| `recoveryAvailable` | `{sessionId,cwd?}` | `bool`: whether this chat has a recovery snapshot from its latest undo |
| `recoveryPreview` | `{sessionId,cwd?}` | `RevertPreview`: files recovery would restore, delete, or skip |
| `recoverLatest` | `{sessionId,cwd?,version?}` | `RevertResult`: restores the files and conversation saved before the latest undo. The snapshot remains until the next undo replaces it. Fails while a turn or job is running, or when the optional preview version is stale |
| `gitInfo` | `{cwd}` | `{repo,root?,branch?,hasCommits}` |
| `worktreeStatus` | `{sessionId,cwd?}` | `{exists,changed,ahead,branch,baseBranch?,into,path,repoRoot}`: `changed` files in the worktree, commits `ahead` of the repo's checkout (`into`) |
| `worktreeMerge` | `{sessionId,cwd?,message?}` | `{merged,nothingToMerge,commit?,conflicts[],into?}`: commits the worktree's changes (message defaults to the session title) and merges its branch into the repo's current checkout with `--no-ff`; conflicts abort the merge and are listed. Fails if the checkout has uncommitted tracked changes |
| `renameSession` | `{sessionId,cwd?,title}` | `bool`; blank title restores the derived one (max 120 chars) |
| `answerAsk` | `{sessionId,callId,answers:[{question,answer,selected?}]}` | `bool` (false: nothing waiting) |
| `answerQuestion` | submitChat's params without `message`, plus `{callId,answers:[{question,answer,selected?}]}` | `TurnInfo`. Answers an `agent_question` card, a question an agent (Codex) asked without stopping its work. The core writes the reply in the agent's own format (for Codex a `<send_user_message_question_reply>` message naming each question) and sends it as the user's message: into the running turn when there is one (a steer), otherwise as a new turn. The row it leaves shows the short form (`> question` then the answer). |
| `cancelAsk` | `{sessionId,callId}` | `bool` |
| `answerApproval` | `{sessionId,callId,decision}` | `bool`; `decision` is `once`, `session`, `folder`, `global` or `deny` (must be one of the card's `choices`); unknown calls fail |
| `permissionsGet` | `{cwd?,sessionId?}` | `{global,folder,session,folders,presets}`; the lists are always empty (there are no rules any more) and `presets` is `["full-access"]` |
| `permissionsSet` | `{scope?,cwd?,rules?}` | same view; kept for older clients, it saves nothing |
| `mcpList` | `{cwd?}` | `MCPOverview`: `{servers: ServerStatus[], globalPath, folderPath?, hasFolderConfig, trusted, errors?: {global?, folder?}}` — global servers plus `cwd`'s own (see MCP servers) |
| `mcpConfig` | `{scope,cwd?}` | `{path, text, exists}`: one `mcp.json` for editing (`scope` `global` or `folder`; a missing file returns a starter `text`) |
| `mcpSetConfig` | `{scope,cwd?,text}` | `MCPOverview`; validates, writes and applies the file. A folder file saved here is trusted |
| `mcpSetEnabled` | `{scope,cwd?,name,enabled}` | `MCPOverview`; sets the server's `enabled` flag in its file (a trusted folder file stays trusted) |
| `mcpRestart` | `{scope,cwd?,name}` | `MCPOverview`; stops the server, clears its failure and starts it |
| `mcpRemove` | `{scope,cwd?,name}` | `MCPOverview`; deletes the server from its `mcp.json` (every other entry and its formatting are kept) and stops it. A trusted folder file stays trusted |
| `mcpTrust` | `{cwd,trust,fingerprint}` | `MCPOverview`; approves (or revokes) the folder's `mcp.json`; `fingerprint` is the listed `folderFingerprint`, and trust fails if the file changed since |
| `mcpParse` | `{text}` | `{servers: {name, config}[]}`: servers read from pasted text — launch commands (`npx`/`uvx`/`docker run`/…, `KEY=value` prefixes, one per line), a Streamable HTTP URL, `claude`/`codex mcp add …` lines or `mcp.json` JSON. Nothing is saved |
| `mcpAdd` | `{scope,cwd?,servers,replace?}` | `MCPOverview`; adds `{name, config}[]` to one `mcp.json` (existing names fail unless `replace`) and starts them. A new or trusted folder file is trusted afterwards; an untrusted one stays untrusted |
| `listAgents` | `{sessionId}` | `AgentInfo[]`: the session's subagents in spawn order with live status (see Subagents) |
| `interruptAgent` | `{sessionId,agentId}` | `AgentInfo`: stops the subagent's running turn and drops its queued follow-ups; an idle agent is returned unchanged. `agentId` may also be the agent's name |
| `sideQuestion` | `{sessionId,cwd?,question,chatId?,provider?,model?}` | `{chatId, answer, model}`: a `/btw` side-chat answer about the session — the running turn's conversation as of its latest model call when one is live, else the saved history — plus that side chat's earlier exchanges, with no tools. Without `chatId` a new side chat starts. The question and answer are saved to `<session dir>/side-chats/<chatId>/chat.json` once the answer arrives (a failed first question leaves no chat); nothing is added to the transcript. One question per chat at a time (a second fails "side chat is busy"). Billed to the session's usage (and budget). Runs on the long pool, so its response can arrive after later requests' |
| `listSideChats` | `{sessionId,cwd?}` | `[{id, title, updatedAt, messageCount}]`: the session's saved side chats, newest first |
| `loadSideChat` | `{sessionId,cwd?,chatId}` | `{id, title, createdAt, updatedAt, messages: [{role, content, model?, createdAt}]}` |
| `deleteSideChat` | `{sessionId,cwd?,chatId}` | `null`; removes the side chat's folder |
| `hooksList` | `{cwd?}` | `HooksOverview`: `{sources: Source[], events}` — the global `config/hooks.json` plus, with `cwd`, the folder's `.paladin/hooks.json`, `.codex/hooks.json` and `.claude/settings.json` (see Hooks). `Source` is `{path, scope, format: paladin\|codex\|claude, exists, editable, trusted, error?, warnings?, text?, handlers: [{key, event, matcher?, command, timeout?, statusMessage?, enabled}]}` |
| `hooksSetConfig` | `{scope,cwd?,text}` | `HooksOverview`; validates and writes the global or folder `hooks.json` (blank `text` deletes it). A folder file saved here is trusted |
| `hooksTrust` | `{cwd,path,trust,fingerprint}` | `HooksOverview`; approves (or revokes) one of the folder's hooks files; `fingerprint` is the listed source's, and trust fails if the file changed since |
| `hooksToggle` | `{cwd?,key,enabled}` | `HooksOverview`; turns one handler on or off |
| `toolsList` | `{cwd?,sessionId?}` | `ToolsOverview`: `{tools: ToolInfo[], pending: string[], behavior: {formatOnWrite, lspDiagnostics, webPrivateNetwork}, languageServers: {id,root,state,pid?,error?}[]}` (see Tool switches) |
| `toolsSet` | `{scope,cwd?,sessionId?,names,enabled}` | `ToolsOverview`; `scope` `global` or `session`; `enabled` `true`/`false`, or `null` to clear the switch |
| `toolBehaviorSet` | `{key,enabled,cwd?,sessionId?}` | `ToolsOverview`; app-wide tool behavior saved in `settings.json`; `key` `formatOnWrite`, `lspDiagnostics` or `webPrivateNetwork` (off by default: lets web tools reach private addresses) |
| `customList` | `{}` | `CustomItem[]`: every editable built-in, by group (System prompt, Tool guidance, Tool descriptions, Modes, Reminders, Subagents, Compaction, Commands, Skills, Settings files): `{id, group, title, description, kind: text\|command\|skill\|json, vars?, customized, enabled?}` (`enabled` for skills) |
| `customGet` | `{id}` | `CustomState`: the item plus `value` (current text), `default`, `customized`, `path` (the override file), `missing?` (placeholders the text no longer uses) and `enabled?` |
| `customSet` | `{id,text}` | `CustomState`; saves an override (text items in `<data>/config/custom/<id>.md`; commands, skills, `settings.json` and `lsp.json` in their own files). Text equal to the default removes the override; JSON files are validated first |
| `customReset` | `{id}` | `CustomState`; deletes the override so the default applies (for `settings.json`: every setting returns to its default) |
| `skillEnabledSet` | `{name,enabled}` | `true`; turns a skill on or off by name (`settings.json` `disabledSkills`), whatever its source |
| `toolsAccept` | `{cwd?,sessionId,names?}` | `ToolsOverview`; the session uses these pending tools (all when `names` is empty) from its next turn |
| `submitChat` | `{sessionId?,message,cwd,provider?,model?,systemPrompt?,resume?,skill?,display?,command?,mode?,compact?,permissions?,attachmentIds?,taggedPaths?}` | `TurnInfo` at once (`state` `running` or `queued`); progress arrives as events (below). `permissions` is ignored: every turn runs with full access (the older `read-only`, `auto` and `full-access` values are still accepted; see Tool permissions and approvals); `command` runs a prompt command with `message` as its arguments; `mode` is `build` (default) or `plan` (read-only tools); `compact:true` runs a manual compaction instead of a model turn (no message needed) |
| `steerChat` | `{sessionId,message,display?}` | `TurnInfo` of the running turn; fails when the session has nothing running (submit instead). The message joins that turn before its next model call (see Steering) |
| `turns` | `{}` | `TurnInfo[]`: every running and queued turn, all sessions |
| `resources` | `{}` | `{at, supported, self:{cpu,rss,procs}, sessions:{[id]:{cpu,rss,procs}}}`: the core process plus each session's running shell process trees (one `ps` sample, cached 1.5s; `cpu` is % of one core, `rss` bytes). `supported:false` off unix |
| `runningJobs` | `{}` | `JobInfo[]`: every shell command still running (id, sessionId, workspace, command, startedAt, elapsedMs, auto), oldest first |
| `killJob` | `{id}` | `JobInfo`; stops a running command from the app and makes sure the next turn sees that the user stopped it |
| `attach` | `{sessionId,cwd?,limit?}` | `{history: HistoryPage, turn: TurnInfo\|null, events: Event[], queued: TurnInfo[], seq}`; `history` is the newest page (`sessionHistoryPage`), `limit` defaults to 120; older rows load with `sessionHistoryPage` |
| `cancelTurn` | `{turnId}` | `bool`: drops a queued turn (or stops it if already running) |

### Codex sessions

Background discovery publishes `{"event":"sessions/changed","seq":...}` (no turn
or selected session) when the sidebar list or its history counts change. Clients
coalesce list reloads and preserve the user's current session and input.

A session opened with `harness:"codex"` runs its turns on the user's own
OpenAI Codex CLI (`codex app-server`, JSON-RPC over stdio) instead of
Paladin's agent loop. Codex keeps its login, models, sandbox and tools;
Paladin keeps the transcript, the approval cards, the usage ledger and the
per-turn undo snapshots. The session's `provider` is `"codex"` and its
`model` a Codex model id (`gpt-5.6-luna`, …); the harness is fixed when the
session is created (`harness` appears on `Session` and `SessionInfo`), and
`submitChat` with `provider:"codex"` on a session that is not a Codex
session fails. One shared `app-server` process serves every Codex session
and is started on first use (`PALADIN_CODEX_BIN` overrides the
executable); each session owns one Codex thread, saved in its metadata and
resumed after a restart. A fork starts a new thread seeded with the
conversation so far.

The turn events are the ordinary ones: `chat/delta`, `chat/reasoning`,
`chat/tool` (`shell` for commands, `apply_patch` for file changes,
`mcp__<server>__<tool>`, `web_search`, `codex_<tool>` for a subagent Codex spawns or talks to, with its prompt, model and each agent's state), `chat/approval` and `chat/usage`.
`mode:"plan"` is Codex's own plan mode (`collaborationMode`; every turn names its
mode, so leaving plan mode sticks): its step list arrives as a `todo` card (and
the session's todo list), its proposed plan streams as text, and its
questions (`request_user_input`) arrive as an `ask` card answered with
`answerAsk` (`cancelAsk` dismisses them and stops the turn).
Newer Codex asks questions without stopping its work (`request_user_input_async`): an agent message with `delivery:"async"` and `questions`, which does not end the turn. Paladin shows it as an `agent_question` card, a `chat/tool` with `arguments` `{questions:[{question,options?}]}` and result `{status:"pending"}` (never as message text), and the user answers whenever they like with `answerQuestion`. The answer is an ordinary user message in Codex's reply envelope (`<send_user_message_question_reply>` around a JSON array of `{answer,question,questionItemId}`, the id being `["request_user_input_async","<card id>",<index>]`), steered into the running turn or sent as a new one. A card reads `{status:"answered",answers:[{question,answer}]}` once a later user message names it: the core works that out from the conversation each time the history is read (`attach`, `sessionHistory`), so it holds across turns, restarts and imported threads, and a reply row carries the short form as `display`.
A command Codex runs in a background terminal outlives its turn: its `shell` card closes with result `{status:"running",output}` and `background:true` in its arguments instead of failing, and Codex's own `item/completed` for it, which arrives after the turn ended, with the old turn's id, rewrites the stored row with the real outcome (`exit_code`, `output`) and publishes `{"event":"session/refresh","sessionId":"..."}` (no turn), on which a client that shows the session re-attaches it. Opening a Codex session also repairs, from Codex's own record, rows an older version closed as `unknown` or `interrupted`, and a running row Paladin can no longer follow reads `unknown`.
Every turn asks Codex for reasoning summaries (`summary`: the style set in Codex's own config, else `auto`), which is what makes its thinking stream as `chat/reasoning`.
`permissions` is ignored: Codex always runs with `full-access`, which is no
sandbox and no questions. Codex rejects settings its
managed requirements forbid, so the core reads them (`configRequirements/read`)
and asks for the closest allowed preset, never a looser one (full access
may use Codex workspace-write where an administrator rules it out); `codexStatus.permissions`
lists the presets Codex accepts as they are. Codex's own "for the session" covers
only the exact command, so the core remembers a `session` answer per kind of
request (a command, a file change) and answers later ones itself, still showing
them as approved cards, until the permission preset changes. A prompt from an
MCP server (`mcpServer/elicitation/request`, which is how Codex's app approvals
arrive) is asked as an `ask` card: one question per form field, the answers sent
back as the form's values, plus a "remember this choice" question when the server
offers one; dismissing it cancels the prompt, and a prompt that needs a web page
is declined. A `$name` in a message names a skill: it goes to Codex as typed, with
the skill attached as Codex's structured skill item. An approval card answers
Codex's request: `once` accepts, `session` accepts for the session and
`deny` declines. `steerChat` becomes Codex's `turn/steer`, `stopChat`
interrupts the turn and stops the commands it still has running (`thread/backgroundTerminals/terminate`), and `thinkingGet`/`thinkingSet` with provider
`"codex"` list and store the model's reasoning efforts.

Slash commands are Codex's own and the core recognizes them at the start of
the message: `/compact` (also `submitChat` with `compact:true`) runs
`thread/compact/start`; `/goal [objective | pause | resume | clear]` shows,
sets or changes the thread's goal; `/review [base <branch> | commit <sha> |
instructions]` runs `review/start`; `/feedback [text]` uploads the thread and
Codex's logs to OpenAI; `/mcp` lists Codex's MCP servers with their state and tool counts; `/fast [on|off]` turns Codex's fast mode (a faster service tier that uses more of the plan) on or off for the model in use, sent as the turn's `serviceTier` (`codexStatus.models[].fastTier` names the tier, absent when the model has none). Their answers arrive as the assistant's reply. Any
other message, a `/init` included, goes to Codex as text. Prompt commands and
skills of Paladin's own (`command`, `skill`) are refused.

A Codex session's history is Codex's too. Each turn's first row records the
turn's own Codex id (`harnessTurn` in the transcript), and that is what lets
Paladin's actions reach Codex's thread: `revertSession` (undo) takes the
thread back with `thread/revert` before any file is restored, so the next
message does not build on what was taken back; `forkSession` makes a fork that
calls `thread/fork` through its last turn when it first runs, so the fork has
Codex's own memory of the conversation. Where Codex cannot do either (a
thread with legacy history, or a session from before turn ids were recorded)
the session moves to a new thread that is told what is left of the
conversation; the undo or fork is never blocked. `codexThreads` lists the
threads Codex has saved from any client and `importCodexThread` opens one as a
session, its history converted to the usual cards and its next message
continuing the thread.

Codex also starts turns on its own, for instance to work toward a goal. Each
shows up as a turn with `resume:true` and no user row, started by the core
rather than by `submitChat`; the client attaches to it like any other turn.

### Turns run in the background

A turn has **no round cap**: it runs until the model replies without
calling a tool, the user stops it, or an error ends it. Guards keep it
from spinning: a call repeated three times in a row — or a 2–4 call
cycle repeated three times — is refused with guidance (the turn goes
on), and compaction gives up after three unproductive attempts.

**Steering:** `steerChat` sends a message into the running turn. It is
added as a user message before the next model call — after the current
tool batch finishes, or right after a final answer, which then keeps the
turn going — and echoed as `chat/steer`. A steer the turn never picked
up (it was already ending) becomes the session's next turn, ahead of
anything queued later; stopping the turn drops it.

**Budget:** an optional tracked-cost limit (`budgetSet`) is checked
before every model call against the session's gateway-reported spend. It
is not a guaranteed spending cap: calls without a reported cost are not
counted, and the call that crosses the limit plus the wrap-up summary
still run, so spend can end above it. Once spent ≥
limit, the turn emits `chat/budget` `reached`, the tools are taken away
and the model is asked for a final done/remaining summary, which ends the
turn (steers wait for a later turn). A turn that starts already over the
limit ends at once without a model call. When a budget is set but the
provider reports no cost, `chat/budget` `unknownCost` warns once per turn
and the limit is not enforced. `usage.json` is written atomically (temp
file + fsync + rename). A ledger that does not decode never counts as
zero spend: the next call renames it to `usage.json.corrupt-<n>` and
starts a new one with `recoveredFrom` naming it, and while the ledger is
corrupt or recovered `chat/budget` `spendIncomplete` warns once per turn
that `spent` is only a lower bound (the limit is still checked against
it, so real spend may already be past the limit).

**Hooks:** user commands run (via `sh -c`) at
`SessionStart` (first turn of a session in this process: `startup`,
`resume`, or `compact` after a summary), `UserPromptSubmit`,
`PreToolUse`, `PostToolUse`, `Stop`, `PreCompact` and `PostCompact`.
Each gets a snake_case JSON object on stdin (`session_id`,
`transcript_path`, `cwd`, `hook_event_name`, `permission_mode`, plus
`prompt`, `tool_name`/`tool_input`/`tool_response`, `stop_hook_active`,
`trigger`, `source` as fitting) — the same contract as Codex and Claude
Code. `transcript_path` is the session's `messages.jsonl` (see
Transcript format below). Exit 2 blocks (stderr is the reason) for events that can block;
stdout JSON may set `continue: false`, `systemMessage`,
`decision: "block"` + `reason`, or `hookSpecificOutput` with
`additionalContext`, `permissionDecision` (`allow` skips the guard's
question; `ask` forces one; `deny`
refuses) and `updatedInput`. A blocking `Stop` hook continues the turn
with its reason (at most 8 times per turn). Folder files only run once
trusted; every run emits `chat/hook`.

Every turn runs in the sidecar's turn hub, independent of any client
request: different sessions run concurrently (at most
`maxConcurrentTurns` from `config/settings.json`, default 4, max 16),
and a message sent to a session that is already busy queues behind it
(FIFO). Extra turns beyond the cap wait in the same queue. `stopChat`
stops the running turn **and** drops the session's queued turns;
`deleteSession` on a busy session stops it and waits for it to land
first. Closing stdin — or SIGTERM/SIGINT — stops every turn, persists
it, then exits.

`taggedPaths` contains absolute file or folder references; `attachmentIds` names session-owned uploads. Both are included in the turn’s `attachments` and in persisted user history.

`TurnInfo` is `{turnId, sessionId, cwd, message, display?, attachments?, skill?,
resume?, permissions?, parentSessionId?, state: queued|running|done,
persisted?, reply?, stopped?, cancelled?, awaitingApproval?, error?,
queuedAt, startedAt?, endedAt?, stats?, index?}`. `index` is the
transcript position of the turn's user row (absent on a resume turn), so
the renderer can attach the turn's change card once it ends. `stats` is the turn's cost,
`{durationMs, tokens, genMs, incomplete?}`: `incomplete: true` marks a stopped or
failed turn, whose working stays expanded in the UI. Older turns omit it.
`tokens` counts generated (completion)
tokens and therefore includes reasoning, `durationMs` is the whole turn's
wall time (tool runs, approvals and retries included), and `genMs` is the
part of it spent inside the model calls themselves, so `tokens / genMs`
is generation speed while `tokens / durationMs` would be turn
throughput. Turns recorded before `genMs` existed carry `0` there and the
renderer shows the duration without a rate. Stats are written on the
turn's transcript line and repeated on `turn/done` so the renderer can
draw the summary under the turn without a second read. `awaitingApproval` is true
while a tool call waits on an approval card. `parentSessionId` marks a
subagent's turn (the session that gave it the work); the desktop does
not notify or toast for those.

`attach` lets a client (re)join a session at any time — after a
renderer reload, or when switching to a session that is working in the
background. It returns the persisted history and the live turn's
events so far (consecutive deltas merged, each tool reduced to its
latest state), snapshotted atomically with `seq`. Apply the snapshot,
then apply live events whose `seq` is greater. `turn.persisted: true`
means the transcript already holds the turn, so `events` is empty.

The prompt file is authoritative: every turn uses it unless the
`submitChat` call carries an explicit `systemPrompt` override. Tool
guidance and examples are compiled per-OS in the core (a Windows turn
never sees sh text, a Unix turn never sees PowerShell text) and always
appended with the machine (OS + arch) and session workspace
environment block. The settings UI edits the file via
`getPrompt`/`setPrompt`/`resetPrompt`. `suggestPrompt` sends the current
editor text and instruction to the selected provider and returns a draft
without changing the file or starting a chat turn.

## Responses (stdout)

Unary:

```json
{"id": 1, "ok": true, "result": [...]}
{"id": 1, "ok": false, "error": "..."}
```

Responses are matched by `id` and can arrive out of request order. The
host dispatches control calls (such as `ping`, `stopChat`, `cancelTurn`,
`answerApproval`, `answerAsk`, `cancelAsk`, `turns`,
`getWorkspace`, `fsHome`, `resolveWorkspace`) outside the worker pools.
Quick controls answer on the request loop; a stop for a specific session
waits for its start gate on an asynchronous helper. Other requests, including
host sampling through `resources`, run on a bounded worker pool:

- session mutations (`submitChat`, `steerChat`, `renameSession`, `forkSession`,
  `deleteSession`, `revertSession`, …) run one at a time per `sessionId`, in
  request order;
- host-wide settings (providers, prompt, memory, permissions, hooks, MCP,
  tools) run one at a time, in request order;
- reads run in any order; `sideQuestion` and `refreshProviders` use a
  separate small pool.

A `stopChat` refuses that session's `submitChat`/`steerChat` requests sent
before it that have not started yet (error `stopped before it started`),
and waits for one already starting so the stop reaches its turn. When
too many requests are in flight a request fails at once with `agent host
is busy, try again`; after stdin closes, queued requests fail with `agent
host is shutting down`.

On stdin EOF, dispatcher shutdown includes admitted stop helpers in the same
grace-period wait as its pool workers. A stop that loses admission to shutdown
receives the existing `agent host is shutting down` error. A grace timeout
does not cancel already running handlers or helpers; repeated dispatcher close
calls retain their immediate return. Signal-driven process exit has a separate
runtime shutdown path.

One host-owned output instance serializes complete JSONL frames from responses,
turn/browser events, PTY output and queued state notices. Direct writes retain
backpressure; MCP, tools and agent state notices queue without blocking their
publishers. Notice order is preserved, with no additional ordering guarantee
across independent producers. Writes retain best-effort delivery without
retries. EOF flushes the notice queue after runtime and dispatcher shutdown;
that flush has no timeout and requires the writer to make progress. The signal
path adds no queue flush or writer join. The output owner does not close stdout.

Terminal cleanup also covers a start already spawning when cleanup runs: if
that process publishes afterward, it receives the same best-effort termination
as registered terminals. The racing start retains its normal terminal-ID
response and existing reader-owned exit delivery. Cleanup does not join spawn
or output, and fresh starts after a close-all remain allowed.

Terminal admission retains the limits of 32 total and 8 per session, counting
starts still spawning as well as registered terminals. Launch failure releases
the reserved slot; successful publication transfers it to the terminal entry
under the same lock. Refusals retain the existing `too many open terminals`
and `too many open terminals for this session` errors.

Events are broadcast for every turn, whoever submitted it. Each carries
`event`, a global strictly increasing `seq`, `sessionId` and `turnId`:

```json
{"event": "turn/queued", "seq": 4, "sessionId": "...", "turnId": "t1-3", "turn": {...TurnInfo}}
{"event": "turn/start",  "seq": 9, "sessionId": "...", "turnId": "t1-3", "turn": {...TurnInfo}}
{"event": "turn/done",   "seq": 31, "sessionId": "...", "turnId": "t1-3", "turn": {...TurnInfo, "state": "done"}}
```

`turn/done` fires for finished, stopped, failed (`error`) and dropped
(`cancelled`) turns; the transcript is already written when it arrives.

Streaming (between `turn/start` and `turn/done`):

```json
{"event": "chat/delta", "seq": 10, "sessionId": "...", "turnId": "t1-3", "delta": "..."}
{"event": "chat/tool", "seq": 11, "sessionId": "...", "turnId": "t1-3", "tool": {...}}
{"event": "chat/protection", "seq": 12, "sessionId": "...", "turnId": "t1-3", "protection": {"turn": 0, "state": "protected"}}
```

Events are written to stdout in `seq` order by one writer that never
holds up the agent. If the client stops reading, the writer buffers up
to about 20,000 events or 8 MB; past that it drops streaming chunks
(`chat/delta`, `chat/reasoning`, `chat/retry`, `chat/compact`,
`chat/hook`, `chat/usage`) but never `turn/*`, `chat/tool`,
`chat/approval`, `chat/steer`, `chat/budget` or `chat/thinkingDropped`.
Once it catches
up it sends

```json
{"event": "host/resync", "seq": 812, "sessionId": "", "turnId": ""}
```

and the client re-reads `turns` and re-`attach`es the sessions it
shows; the turns themselves are unaffected.

More streaming events:

```json
{"event": "chat/retry", "sessionId": "...", "retry": {"attempt": 1, "max": 6, "delayMs": 2000, "reason": "status 503: overloaded"}}
{"event": "chat/compact", "sessionId": "...", "compaction": {"phase": "start", "reason": "auto", "tokensBefore": 170000}}
{"event": "chat/compact", "sessionId": "...", "compaction": {"phase": "done", "reason": "auto", "tokensBefore": 170000, "tokensAfter": 30000, "summary": "..."}}
```

- `chat/retry`: a round failed with a transient provider error (429,
  5xx, timeout, stalled stream) before producing output and runs again
  after `delayMs` (exponential backoff, or the server's Retry-After
  header or a wait hint in its error message). Any progress resets the
  retry budget.
- `chat/compact`: context compaction. `reason` is `auto` (the next
  request would fill the configured threshold of the known or assumed context window; default 90%), `overflow` (the
  provider rejected the prompt as too long), or `manual` (the user ran
  `/compact`). `phase` is `start`, then `done` (with `summary`, the
  model-written summary) or `failed` (with `error`). The older
  conversation is replaced
  by a model-written summary; the transcript keeps everything, and
  `sessionHistory` shows a `{"role": "system", "kind": "compaction",
  "content": "<summary>", "compaction": {"reason": "auto", "tokensBefore": 170000, "tokensAfter": 30000}}` divider where it happened. Codex does not expose a summary or token counts on its compaction item: its divider has empty content and omits unknown counts in the label. Local `/compact` command rows survive history sync. Older transcripts may also lack the token counts. A turn may
  compact any number of times; three compactions in a row that fail or
  leave the context over the threshold stop compaction for the turn, and a later
  overflow then fails it.
- `chat/steer`: `{"steer": {"message", "display?"}}` — a message sent
  with `steerChat` joined the conversation here, as a user message.
- `chat/budget`: `{"budget": {"state", "spent", "limit", "ended?"}}` —
  `state` `reached` (the turn is wrapping up with a summary; with
  `ended: true` it was over the limit before any model call and ends at
  once), `unknownCost` (the provider reports no cost, so the limit
  cannot be enforced) or `spendIncomplete` (the usage ledger was
  corrupt; `spent` is a lower bound).
- `chat/reasoning`: `{"reasoning": "..."}` — a piece of the model's
  thinking, streamed apart from the answer. It is saved on the round's
  assistant message and `sessionHistory` shows it as a
  `{"role": "assistant", "kind": "thinking", "content": "..."}` row
  before that message. The provider's replayable form of it (encrypted
  state included) is stored with the message too and sent back on later
  rounds, so the model keeps its own reasoning; to a different model only
  the readable text goes back, as `<prior_reasoning>`.
- `chat/thinkingDropped`: `{"thinkingDropped": "high"}` — the provider
  rejected the model's thinking level, so the call was retried without
  it. The level stays off for that model until it is changed or the
  provider is reconfigured.
- `chat/hook`: `{"hook": {"event", "command", "outcome", "message?"}}` — a hook ran and did something worth showing:
  `outcome` is `blocked`, `context`, `error`, `stopped` or `message`.
- `chat/notice`: `{"notice": {"kind": "info"|"warning"|"error", "text"}}` — something the harness running the turn
  wants the user to know. A Codex turn raises them for Codex's own warnings, a model switch (`model/rerouted`),
  an MCP server that failed to start, a hook that stopped the turn, and the account-level warnings (a broken
  config, a deprecated setting) that arrived since the last turn, each shown once.
  A turn also raises an `info` one when a memory recall is skipped because that entry is already in the
  conversation (an entry is recalled once; it becomes eligible again only when compaction or undo has removed its reminder from the conversation).
- `chat/usage`: `{}` — one LLM call's tokens and cost were written to
  the session's usage ledger. The client refetches `sessionUsage` (which
  knows the model's context window and running totals) so the spend and
  context-fill pill move after **every** call, not only at `turn/done`.
  The event is a signal with no payload and is droppable: a later call
  or `turn/done` refreshes the same reading.
- `chat/protection` reports the turn's snapshot status before the model
  starts. `state` is `protected`, `partial`, `unavailable`, or `unknown`;
  `reason` explains an issue, `excluded` lists up to 100 uncaptured files or
  folders, and `truncated` says the list is incomplete.
- Tool calls cut short by stop or a crash settle as `failed` `chat/tool`
  events with an `aborted` result, so no row is left spinning.

Blocking tools: `ask` registers a pending call and blocks the turn
until the UI resolves it. A running `ask` tool event opens the
question wizard (one question at a time, arrows move, Enter advances,
review screen, Submit sends `answerAsk`); Esc sends `cancelAsk` and
stops the turn. Settled `ask` events close the wizard. Answers arrive
as the tool result (`{"answers":[{"question","answer"}]}`) and the
turn continues on its own. A question with `multiple:true` takes any
number of options: the UI sends `selected:[…]` (and `answer` joined
with ", ").

### Tool permissions and approvals

Paladin does not install an OS sandbox around native tools, shell jobs or
formatters. Agents run with full freedom and the user's ordinary account
privileges; browser and Electron isolation are separate and remain enabled.
There are no session modes and no saved rules. The older `permissions` values
(`read-only`, `auto`, `full-access`) are accepted on the wire and mean the same.

One safety net remains, the guard in `core/internal/permission/`. It reads each
native shell command (quotes, pipes, `sudo`, `bash -c` and `$(...)` unwrapped) and
each file tool path, and asks the user once before:

- wipe-style deletes: `rm -rf` on `/`, the home folder or a parent of it, a system
  folder, a top-level folder of the home folder, or the workspace itself or its
  parent; `find -delete` there; `dd`/`mkfs`/`diskutil erase` on disks; fork bombs;
  recursive `chmod`/`chown` on those places;
- exposing ports: tunnels (ngrok, cloudflared), `ssh -R`, listeners on all
  interfaces (`0.0.0.0`, `nc -l`, `python -m http.server`), published container
  ports, firewall changes;
- credential theft or startup persistence: SSH, cloud, kube, keychain and similar
  files, environment variables sent to the network, downloads piped into a
  shell, edits to shell startup files, cron and launchd.

A card offers only `once` or `deny`; nothing is remembered. A PreToolUse hook's
`allow` skips the question and `ask` forces one. Plan mode (a task mode, not a
permission mode) still refuses edits and non-inspection commands and asks for every
MCP call. Pending approvals are persisted and replayed at their latest state by
`attach`.

```json
{"event":"chat/approval","sessionId":"...","approval":{"id":"c1","tool":"shell","kind":"shell","command":"rm -rf ~","reasons":["would delete a very broad or protected location"],"destructive":true,"choices":["once","deny"],"state":"pending"}}
```

The turn waits for `answerApproval`; the card then becomes approved or denied
(`decision: "interrupted"` if stopped). The guard is a seatbelt, not a sandbox: it
reads commands the way a person would and can be evaded by obfuscation. There are
no sandbox status fields or local escalation cards. External Codex permissions
requests use `kind: "permissions"` and retain Codex's own approval semantics.

**External Codex sessions.** Codex owns its execution policy and always runs with
its unrestricted policy where
managed requirements permit it. Removing Paladin's sandbox does not disable
Codex's or an administrator's enforcement.

**Redaction.** Tool output, provider errors and sidecar logs continue masking
known secret patterns and stored provider keys. Built-in `read` returns file
contents unmasked so edits can match. Redaction is best effort.

### MCP servers

`mcpAdd` uses typed parameter decoding: incompatible field types return
`invalid params` errors, while empty/null parameters reach the existing
`no servers to add` validation. Unknown fields remain accepted. The other MCP
methods use lenient field access: missing/wrongly typed strings become empty,
and missing/wrongly typed flags become false. `mcpParse` therefore reports its
existing empty-snippet error when `text` is missing or not a string. Parsing
does not save configuration or start a server.

Servers come from `config/mcp.json` in the data dir (global) and
`<folder>/.paladin/mcp.json` (folder), both in the common shape:

```json
{"mcpServers": {"github": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-github"], "env": {"GITHUB_TOKEN": "${GITHUB_TOKEN}"}},
                "docs": {"type": "http", "url": "https://example.com/mcp", "headers": {"Authorization": "Bearer ${DOCS_TOKEN}"}}}}
```

Per server: `type` (`stdio`/`http`, inferred), `command`, `args`, `env`,
`cwd`, `url`, `headers`, `enabled`, `startupTimeoutSec` (30),
`toolTimeoutSec` (120), `allowedTools`, `deniedTools`. Strings expand
`${VAR}`, `${VAR:-default}` and `${workspaceFolder}`. Transports are
stdio and Streamable HTTP; legacy SSE is rejected.

Tools appear to the model as `mcp__<server>__<tool>`. A folder server
replaces a global one of the same name (`shadowed: true` on the
global). Folder servers run only once the user trusts that exact file
(`mcpTrust`); any outside edit needs trust again. Servers start lazily
on a turn's first use (global ones also at launch); a turn waits for
starting servers, never for failed ones. A server that fails to start
stays `failed` until its config changes or `mcpRestart`; one that dies
after starting restarts on next use (3 times per 5 minutes).

Web requests (`web_fetch`, and `browser` `open`) pass the gate as
`kind: "web"` cards with `host` and `url`. They run under a `web` allow
rule whose pattern is a domain (it covers its subdomains) or `*`, or ask
once/session/folder/global/deny and remember the host. A service on
this machine is `localhost:PORT` whichever name the URL used: only a
rule naming that port allows it (`*` does not), so each local port asks
once. Full access runs them; deny rules (a deny `*` included) win.

A tool the workspace itself ships (a formatter or language server in
`node_modules/.bin` or a virtualenv, or a server that runs the
project's own code: rust-analyzer, typescript-language-server with the
project's TypeScript) asks before it first runs, as a `kind: "project"`
card on the call that would start it: `command` names the tool, `path`
the folder, and the choices are session/folder/deny. A `project` rule
(an absolute folder) remembers the answer; a refusal is kept for the
session. Without it, Paladin uses a copy installed outside the
workspace, or skips the tool. Writes into `.git`, `.paladin`, `.claude`,
`node_modules` or a virtualenv are blocked in Read-Only; tool
review can ask once/session/deny, while Full Access permits them.

MCP calls pass the gate as `kind: "mcp"` cards with `server`, `mcpTool`
and `args`. Tool annotations come from the server and are not trusted:
`readOnlyHint` neither skips the question nor lets calls run in
parallel (MCP calls always run one at a time). Tools with
`destructiveHint` always ask `once`/`deny`; others run under an
`mcp` allow rule or ask and can remember `server/tool`. Full access
runs everything; deny rules win over everything. Plan mode keeps all
MCP tools but asks `once`/`deny` for every call, even under full
access, allow rules or a hook's allow. Refusals name `server/tool`.
Server instructions join the system prompt.

```json
{"event": "mcp/status", "server": {"name": "github", "scope": "global", "transport": "stdio", "state": "ready", "tools": [{"name": "search", "exposed": "mcp__github__search", "readOnly": true, "destructive": false}], "server": {"name": "github-mcp", "version": "1.0"}, "stderr": "...", "restarts": 0}}
```

`state` is `disabled`, `untrusted`, `stopped`, `starting`, `ready`,
`failed` (with `error`) or `removed`. The event has no `sessionId`.

### Tool switches

Every tool (built-in and MCP) is on unless switched off. A session's
switch beats the global one (`config/tools.json`); session switches and
the tools a session has seen live in its `meta.json` under `tools`.
`ToolInfo` is `{name, description?, source: builtin|mcp, server?, tool?,
readOnly?, destructive?, global?, session?, enabled, pending?}`; MCP
tools are listed while their server is ready. When built-in tools are
off, the system prompt says so.

A session's first turn takes every switched-on tool. After that, tools
it has not seen (a new MCP server, a server adding tools, a new
built-in) are held back, since changing the tool list throws away the
prompt cache: the turn runs without them and emits

```json
{"event": "tools/pending", "sessionId": "…", "pending": ["mcp__github__search"]}
```

`toolsAccept` (or switching the tool on for the session) lets the next
turn use them. Tools that disappear are simply dropped. New sessions
never have pending tools.

### Subagents

A turn can delegate focused work to **subagents** with six tools:
`spawn_agent`, `send_message`, `followup_task`, `wait`,
`interrupt_agent` and `list_agents`. Each subagent is a persistent child
session stored beside its parent (`sessions/<encoded-cwd>/<child-uuid>/`);
its `meta.json` has `subagent: {parentId, parentTurnId, spawnCallId, type,
name, task, forkTurns, status, result?, error?, reported, completionId?,
updatedAt}` and
the parent's lists the child ids under `children`. `SessionInfo` carries
both (`subagent` with a live `status`, `children`), so `listSessions`
can nest children under their parent after a restart. A subagent is not
a fork: `forkedFrom` stays empty.

Definitions are JSON files at `~/.config/paladin/agents/<name>/agent.json`
(or `<PALADIN_DATA_DIR>/agents` when data is relocated; `PALADIN_AGENTS_DIR`
overrides the directory). The shipped `explore` and `reviewer` files are
created if absent and never overwrite existing files. `/create-agent` and
the `create-agent` skill provide a compact live catalog of available tools
and MCP servers to help create definitions. For example:

```json
{"name":"review-tests","description":"Review tests","permissions":"read-only","tools":{"read":true,"grep":true},"mcp":{"example":["lookup"]},"role":"Review the requested tests."}
```

`permissions` is `read-only` or `read-write`; `tools` selects exact builtin
names, and `mcp` maps server names to tool names (`*` selects
the server's tools). Read-only agents do not get mutating builtins, the
browser or memory writes, and receive MCP tools only when the server marks them read-only;
MCP hints are not a guarantee. Child tools are further narrowed by the
parent's accepted tools, switches, permission preset and plan mode. Agent
management tools remain unavailable to children. Changes apply to newly
spawned children on the next turn; each child retains its selected definition in its metadata
for follow-ups and restarts. The internal memory reviewer keeps its restricted
tool set. Existing Settings → Customize role overrides for shipped types take
precedence over the corresponding file role. Children run on the
parent's provider (a `model` override must be one the provider lists)
with the parent's permission preset, through the same hub, approvals,
hooks and budget. Spend is shared: a child counts toward its
parent's budget limit and the family's usage is summed.

`fork_turns` is `none` (default: the child sees only its task) or `all`
(it also gets a copy of the parent's finished turns, cut at a pending
undo; the running turn is never copied). At most `maxSubagents`
(settings, default 5) children may be queued or running per parent.
The limit and name checks are atomic with the child's creation (one
gate per parent, so parents never wait on each other), so parallel
`spawn_agent` calls cannot overshoot the limit or share a name,
and a `followup_task` that reactivates a finished child needs a free
slot too.

Each finished child result is delivered to the parent: as the
`wait` result, as a notify row (`agent` tool name, content
`{"event":"subagent_finished",…}`) drained before the parent's next
model call, or — when the parent is idle — by starting a parent turn
with `resume:true` to read it. Each result has a
`completionId` (`<child id>#<child turn id>`), used as the notify row's
tool-call id and returned as `completion_id` by `wait`, so the
parent transcript records which results it holds. A delivered result is
marked `reported` only once the parent turn that took it is saved; if
that turn's save fails it goes back to the parent's mailbox, and after
a crash before the save the restart delivers it again. On restart, an
unreported result whose `completionId` is already in the parent
transcript (a crash between the save and the `reported` write) is
marked reported instead of delivered again. Delivery is therefore
exactly once, including across crashes; a failed `reported` write is
logged and settled by the same check at the next restart. A child stopped by its parent (or by
stopping the parent) is not reported back. `wait` blocks the turn until
a named subagent or shell job (`target`: an agent_id, name or job_id)
finishes — or, with no target, until any child or running job of the
session does — and everything else that finishes meanwhile is returned
in the same batch; a `notify:false` job's completion rides along only
when it is the named target. It lends the
parent's hub slot, so a child runs even with `maxConcurrentTurns: 1`.
Its `settle` array marks activity-list steps finished, keeping the
unfinished-plan guard quiet while the turn holds. On `timeout_ms`
(default 60 s, clamped 1 s–10 min) or a stop, nothing is consumed.
After a restart, a child whose turn was cut off reads `interrupted` and
unreported results are delivered on the parent's next turn.

`submitChat` into a subagent session fails: only its parent starts new
work. `steerChat` is different — the user may watch a child's live
window and guide it while it runs, so a steer joins that turn exactly as
it does for a normal session. With nothing running it still fails, so a
finished child stays read-only. Stopping its turn
(`stopChat`/`interruptAgent`) works, and the parent is told. Deleting a
parent deletes its children.

Status changes stream as

```json
{"event": "agents/changed", "parentSessionId": "…", "agent": {"agentId": "…", "parentSessionId": "…", "name": "explore-1", "type": "explore", "task": "…", "forkTurns": "none", "status": "running", "result": "…", "error": "…", "updatedAt": 1767225600000}}
```

with `status` one of `queued`, `running`, `completed`, `failed`,
`interrupted`. The child's own turn events stream like any session's.

### Undo and worktrees

Before each user turn, Paladin snapshots the session's folder in a shadow
git repo (`snapshots/<folder>-<hash>/`, never the project's own `.git`). Snapshots
skip the project's ignored files, dependency/cache folders, binaries
and files over 10 MiB, and turn off for `/`, the home folder or folders
with more than 50,000 files; `PALADIN_SNAPSHOTS=off` disables them.
Without git, undo reverts only the conversation (`snapshots:false`).
Individual tool calls are not bracketed by snapshots.

The renderer paints transcripts in pages: `attach` and
`sessionHistoryPage` return one `HistoryPage`, and `sessionHistoryPage`
with the previous `start` loads older rows. `sessionImages` returns
just the image rows, which is what a finished turn needs to mount a
screenshot without downloading the transcript.

The host serves cold pages from a derived index of physical-turn byte
offsets and rendering metadata. Legacy sessions build that index once;
missing or stale indexes rebuild from `messages.jsonl`. This is an
implementation detail and does not change row ordinals or the wire shape.

`sessionHistory` rows set `incomplete: true` throughout a stopped/failed persisted
turn (including pre-steer rows on older pages), so partial work stays expanded.
Rows carry `stats` (`{durationMs, tokens, genMs, incomplete?}`, optional) on
the row that ends a turn — its last row, which is what survives paging:
a page of the newest rows begins mid-turn, so the turn's first row is
often not in it. A user row also carries `index`, its transcript
position and, for a turn start, `protection` with its snapshot status.
Older turns beyond the retention boundary report `expired`. A reopened session therefore shows the same end-of-turn
summary the live turn did.
`revertSession` restores the folder to the snapshot taken before that
user message, exactly: files changed since go back to their old content,
and files created since are deleted. It then drops that message and
everything after it from the transcript. Before that, a recovery snapshot
keeps the conversation and folder state so `recoverLatest` can restore them.
Changes made by the user or another session after the turn can be overwritten;
the preview lists affected files without claiming who changed them.
Every user turn stays eligible for revert, however
many there are: snapshots are content-addressed, so retaining history
costs one tree hash per turn plus the files it actually changed. The
Changes and session-diff views use the same snapshot history.

Shell commands belong to the session that started them: `status` and
`cancel` with another session's `job_id` (including a subagent's) fails as an
unknown job. A foreground call waits up to 120 s; a command still running after
that is moved to the background automatically and returns its `job_id`, and
the process keeps running until it exits or is cancelled. No shell command has
a timeout (`timeout_ms` is gone). There is no `wait` action: calling it returns
an error that tells the model it will be notified. Background jobs are
watched instead. An auto-backgrounded job, and a `background: true` job that
has not passed `notify: false`, report their completion through the session's
notice stream, and that notice wakes an idle session. While such a job runs
the sidecar samples its log size every 30 s (no model call) and adds a notice
only when there is a reason, each carrying the last 5 lines of the log as
`last_output`: a `job_progress` notice once an hour while the log keeps
growing; a `job_stalled` notice after 10 minutes with no new output; and a
`job_stuck` notice after 30 minutes, the last until the job prints again. New
output resets the silent window. None of these notices stops the job: the
model decides whether to `cancel` it. When a foreground call hands the job to
the background it returns `status: "running"` with `output` holding the last
5 lines of the log so far, and a `note` that says earlier output was omitted
when the peek read only the log's tail. The `status` action reports the same
fields but no output.
They are tracked separately: the sidecar keeps a record in
`<sessionDir>/jobs/<jobId>.json` (`status` running/done/failed/cancelled,
`startedAt`, `endedAt`, `exitCode`, `command`, `finalized`) so the app can
list and stop them. A finished or cancelled job is finalized exactly once.
`revertSession` fails while one of the session's jobs is still running, or
while a job left by an earlier sidecar process is still alive. A recycled
pid can cause a false refusal; where process groups cannot be probed
(Windows) the job is treated as ended. Undo takes its snapshot at the start
of a turn, so a job's files belong to that turn.

Commands and tools run at the same priority as the user's terminal. They do
not hold a folder-wide lock while they run; only a revert briefly serializes
the folder with other reverts. Sessions that need real isolation should use a
worktree.

`write` with `overwrite` on an existing file needs this session to have
read the whole current version (line 1 to EOF, in one read or
consecutive pages of an unchanged file) or to have written it last;
otherwise it returns a conflict result (`conflict: true`, `reason`
`unread`, `stale` or `changed`) and writes nothing. A read that cut a
long line (`… [truncated]`) does not count: the conflict's `reason` is
`truncated` and the model is told to use `edit`, which never needs a
full read.

Worktrees live in `worktrees/<repo>-<hash>/<slug>` on branch
`paladin/<slug>`, created from the repo's HEAD commit (uncommitted
changes stay behind). The session's cwd is the matching subfolder. Its
system prompt says it works in a worktree, folder memory stays keyed on
the original folder, and approved shell calls use ordinary user access to the
repository shared Git directory.

Knowledge in the system prompt, in cache-stable order:
1. `AGENTS.md` instructions — global `config/AGENTS.md`, then each
   directory from the git root down to the session cwd (per directory
   the first of `AGENTS.override.md`, `AGENTS.md`, `CLAUDE.md`).
2. The skill catalog (names + descriptions); the model loads a body
   with the `skill` tool.
3. Memory, Hermes-style: `memory/USER.md`, `memory/MEMORY.md` and
   `memory/projects/<key>/MEMORY.md` for the folder, bounded `§`-joined
   entries written by the `memory` tool (file-locked, so sessions of the
   same folder never clobber each other). Each session freezes a
   snapshot at its first turn (`memory_snapshot.md`); writes land on
   disk at once and reach other sessions on their next snapshot.

Prompt commands: `.paladin/commands/<name>.md` (workspace) shadows
`config/commands/<name>.md` (global) shadows built-ins (`init`,
`review`). Front matter: `description`, `argument-hint`, `mode`.
The body expands `$ARGUMENTS` and `$1`..`$9`; history shows the
typed `/name args` (`display`) while the model sees the expansion.

Skills: the composer attaches a skill by name (`/skill <name>` picker
or hand-typed line) and the `submitChat` call carries it separately in
`skill`. The sidecar loads `<name>/SKILL.md` (workspace
`.paladin/skills/` shadows global `config/skills/`) and injects its
content into the model-facing user message before the LLM call — the
composer and picker never carry the content. Unknown or oversize
skills fail the turn with a `not found` / `exceeds` error; `listSkills`
never returns content.

## Transcript format

`<session dir>/messages.jsonl` holds one JSON object per line. A turn
is written as a single line, `{"turn": {"messages": [Message, ...]}}`,
and synced, so a crash or failed write leaves all of a turn or none of
it; a failed write is cut back off the file. Lines written by older
builds, forks and subagent snapshots hold one `Message` each. Readers
must accept both; message indexes (undo, `revertPreview`) count the
messages inside turn lines. An unterminated last line is a torn write
and is ignored (the next append removes it); any other line that does
not decode is an error. Builds before this format show a turn line as
an empty row.

While a turn is running, `active-turn.json` stores a durable checkpoint
of its input, completed model rounds, tool calls and results, and recent
streamed text. An OS file lock prevents another live process from treating
it as abandoned. On opening or reading a session after a crash, Paladin
appends the checkpoint as an interrupted turn. Calls whose results were not
saved receive an explicit unknown-outcome result; recovery never runs them.
The user can continue with a new message. Each committed turn carries a
`journalId` so a crash between transcript commit and journal cleanup does
not duplicate it. Live text is checkpointed at most once per second, so the
latest uncheckpointed fragment can be lost.

`<session dir>/summary.json` caches what `listSessions` shows (message
count, fallback title) and the byte offset it has read up to, so a
listing reads only what was appended since. It is rebuilt from
`messages.jsonl` whenever it is missing, unreadable, or does not match
the file (a rewrite such as undo drops it), and may be deleted freely.
A session whose `meta.json` cannot be read, or whose transcript has a
line that does not decode, is listed with `damaged` instead of being
skipped.

## Electron side

- `sidecar.ts` owns the agent-host process and a `pending` map
  `id -> {resolve, reject}`; unary `agent:invoke` resolves on the
  matching `{id}` line, whatever order replies arrive in.
- Every call has a deadline: 30s for reads (the dispatcher's read
  methods), 10 min for `sideQuestion` and `refreshProviders`, and 120s for
  everything else. A timed-out mutation rejects with `agent-host did not
  answer <method> within <n>s; it may still have completed, ...`. The
  bridge never retries a call; a late reply is dropped.
- More than 512 calls awaiting replies, or 16 MB of request bytes the
  host has not read, rejects new calls with `agent-host is busy, try
  again` (the host's own queue answers the same way).
- A reply whose id is known but which is not valid JSON, or lacks a
  boolean `ok`, rejects that call with `agent-host sent a malformed
  reply to <method>`. Other stray lines are logged and ignored.
- If the sidecar exits unexpectedly, in-flight calls reject with
  `agent-host exited`, calls made while it is down reject with
  `agent-host is not running`, and it is restarted with exponential
  backoff (0.5s doubling to 30s; reset after 60s of uptime). Once the
  new process answers a `ping`, the renderer receives
  `{"event": "host/restarted"}` (no `sessionId`, sent by Electron, not
  the sidecar): it ends the turns that died with the old process and
  re-reads `turns`.
- After 10 crashes in a row (no 60 s of uptime between them) the sidecar
  is left stopped: calls reject with `agent-host stopped after repeated
  crashes` and the renderer receives `{"event": "host/failed",
  "message": "..."}`, which it shows as an error notice. A reply or event
  line longer than 32 MiB counts as a broken host: it is killed and
  restarted like a crash.
- Every `chat/*` and `turn/*` event is forwarded to the renderer on
  `agent:event`; the renderer routes it by `sessionId`, so any number
  of sessions stream at once and a session keeps updating while it is
  not shown. The renderer submits with `submitChat` and re-joins
  sessions with `attach`.
- The sidecar outlives the window: on macOS closing the window keeps
  the app (and running turns) alive in the dock, and reopening
  re-attaches. When the window is unfocused or closed, `turn/done` and
  a running `ask` raise a native notification; clicking it opens that
  session (`app:open-session`, or `app:takePendingOpen` after a fresh
  window boots).
- Quitting closes the sidecar's stdin and waits up to 8s for it to
  persist and exit before killing it.
- IPC inputs are validated in main: guest views and
  `shell:openExternal` accept only `http(s)` URLs (plus `mailto:` for
  openExternal), and `views:setBounds` needs finite numbers.
- `contracts/desktopBridge.d.ts` defines the renderer's desktop capabilities;
  preload's exposed object is checked against it. Voice messages are declared
  in `contracts/voice.d.ts`. These shared types do not replace runtime input
  validation, and add no channels or runtime privileges.
- `electron/trustedIpc.ts` gates main-window IPC against the current frame's
  identity. `electron/browserIpc.ts` decodes user browser actions and fields;
  browser execution/navigation policies remain in the browser modules.
- Agent-browser actions include tabs/new_tab/switch_tab/close_tab, iframe paths,
  scroll/check/uncheck/drag, upload/downloads/download, diagnostics, dialog,
  viewport and handoff, in addition to the original actions. Browser requests
  carry camelCase `tabId`, `framePath`, `targetSelector`, `deltaX`/`deltaY`,
  `waitState`, `width`/`height`, `mobile`, `accept`, `downloadId` and upload
  `files:[{name,mimeType,data}]` (base64 bytes). Transfers are limited to 8 MiB.
  Download replies carry fileName/fileBase64; the core persists bytes in the
  session's browser/downloads directory, so SSH mode does not expose desktop paths.
- Trusted-renderer `browser:action(sessionId,args)` permits tabs, navigation,
  viewport, diagnostics and dialogs. `browser:control(sessionId,"user"|"agent")`
  changes ownership. A model cannot set the trusted `fromUser` flag; agent
  actions fail during handoff until the user returns control. Browser events
  include tabs `[{id,title,url,active}]`, control and any pending dialog.
- Agent tabs share one ephemeral profile per session. Popup WebContents are
  adopted into guarded views, preserving opener messaging. Only owned pages,
  frames and workers reach the CDP bridge; no remote debugging port exists.
- WebContentsViews (`views:*` IPC) back the side pane's web tabs and the
  agent browser. Personal web tabs can also open without a chat and use
  one shared persistent partition (`persist:paladin-sites`) so persistent
  sign-in cookies carry over. The agent browser uses a separate in-memory
  partition per chat. Agent activity shows the browser tab, or a sidebar
  indicator for a background chat; `browser/activity` accompanies tool actions.
  Secure personal sign-in popups use the personal partition. Each open
  web tab owns a live guest: switching away detaches and throttles it,
  and closing the tab (or reloading the renderer) destroys it. The
  renderer sends `views:back`, `views:forward` and gets `views:state`
  (`name,url,title,canGoBack,canGoForward`) after navigations so the
  address bar and tab title stay truthful.
- Native views always draw above renderer HTML. When a menu, modal, drawer or
  card overlaps the page, the renderer calls `views:snapshot` (a `capturePage`
  of the web tab or local browser), shows that still in the surface, hides the
  live view, and restores it when the overlay closes.
- The window is frameless; the renderer owns the title bar and sends
  `window:*` for minimize/maximize/close. `views:setTheme` mirrors the
  shell theme onto each guest view's background so the native surface
  never flashes white before the page paints.

### IDE end-to-end test

The IDE renderer uses `listSessions`, `fsList`, `ideReadFile`, `ideSaveFile`, and terminal methods against the
active core, including SSH cores. To run its opt-in renderer-to-sidecar test,
build `agent-host` locally and set `PALADIN_IDE_REAL_HOST` to the binary path
when running `pnpm exec playwright test e2e/ide-real.spec.ts`.
