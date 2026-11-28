// live.ts keeps every session's turns live at once. The sidecar runs
// turns in the background and publishes their events for all sessions;
// this module routes them into per-session data buffers. Only shown
// surfaces build and update chat rows. Opening a session re-attaches: persisted
// history from the sidecar plus whatever is still running or queued.

import * as api from "../core/api";
import { inputEl, messagesEl, pauseBtn, sendBtn, statusDetailEl, steerBtn } from "../core/dom";
import { state } from "../core/state";
import { sessionActivityChanged } from "../core/sessionActivity";
import type { Approval, AttachSnapshot, MessageInfo, ToolInfo, TurnEvent, TurnInfo } from "../core/types";
import { setStatus } from "../ui/status";
import { toast } from "../ui/toast";
import { escapeHtml } from "../core/format";
import { createTurn, dismissGreeting, followTail, scrollToBottom, mountLinkCards } from "./chatView";
import { mountImage, mountUserAttachments, mountUserImage, registerImage } from "./mediaGallery";
import { TurnView } from "./turnView";
import { isCodexSession } from "../adapters/codex/workGroup";
import { handleAskToolEvent } from "./ask";
import { handleTodoToolEvent, refreshTodos } from "./todos";
import { refreshUsage, scheduleUsageRefresh } from "./usage";
import { onAgentsChanged, renderSessions, scheduleRefreshSessions } from "./sessions";
import { refreshSkillsCache } from "./skills";
import { refreshWorktreeBar, syncWorktreeChip } from "./worktrees";
import { syncBudget, scheduleBudgetRefresh } from "./budget";
import { showContextBox } from "./contextBox";
import { hideLiveChanges, noteToolChange, refreshChanges } from "./sidePane";
import { createTurnStats } from "./turnStats";
import { foldBody, foldWork } from "./workedFold";
import { paintProtection } from "./snapshotProtection";
import { PHASE_TEXT, formatElapsed, workingLabel, workingStatus, type WorkingPhase } from "./workingBar";
import { appMode } from "./appMode";

export type LiveBadge = "" | "running" | "queued" | "done" | "error" | "input" | "approval";

type Entry = {
  sessionId: string;
  // root holds this session's live rows; display:contents, so its rows
  // lay out as direct children of #messages.
  root: HTMLElement;
  running: TurnInfo | null;
  queued: TurnInfo[];
  views: Map<string, TurnView>;
  landed: Map<string, { view: TurnView; turn: TurnInfo; user: HTMLElement | null }>;
  paintCallbacks: (() => void)[];
  showing: boolean;
  userExtras: Map<string, { protection?: TurnEvent["protection"]; attachments?: MessageInfo["attachments"] }>;
  users: Map<string, HTMLElement>;
  // Outcome badge for a session finished while not on screen.
  badge: "" | "done" | "error";
  asks: Map<string, ToolInfo>;
  // Approval cards still waiting on the user, by call id.
  approvals: Map<string, Approval>;
  // The sidecar said a turn awaits approval before we saw its events.
  awaitingHint: boolean;
  // Events that land while an attach is in flight wait here.
  attaching: TurnEvent[] | null;
  // Recently finished turn ids: a late submit reply must not revive them.
  finished: Set<string>;
  // What the running turn is doing, for the working bar: tools still
  // running (id → label) and whether the reply is streaming.
  tools: Map<string, string>;
  phase: WorkingPhase;
  since: number;
  // lastUsed orders idle live roots for eviction.
  lastUsed: number;
};

// MAX_IDLE_ENTRIES bounds detached rows and completed-turn backlogs kept
// in memory. Only a handful of recent sessions need to stay hot.
const MAX_IDLE_ENTRIES = 12;

const entries = new Map<string, Entry>();
const defaultPlaceholder = inputEl.placeholder;
let wired = false;

function entry(sessionId: string): Entry {
  let e = entries.get(sessionId);
  if (!e) {
    const root = document.createElement("div");
    root.className = "live-root";
    root.dataset.liveSession = sessionId;
    e = {
      sessionId,
      root,
      running: null,
      queued: [],
      views: new Map(),
      landed: new Map(),
      paintCallbacks: [],
      showing: false,
      userExtras: new Map(),
      users: new Map(),
      badge: "",
      asks: new Map(),
      approvals: new Map(),
      awaitingHint: false,
      attaching: null,
      finished: new Set(),
      tools: new Map(),
      phase: "thinking",
      since: 0,
      lastUsed: Date.now(),
    };
    entries.set(sessionId, e);
    trimIdleEntries();
  }
  e.lastUsed = Date.now();
  return e;
}

// trimIdleEntries drops detached roots that are idle: no turn, no
// queued work, no pending question or approval. Unread badges survive
// row eviction. Mounted roots are never touched; reopening a dropped
// session rebuilds its rows from history.
function trimIdleEntries(): void {
  const idle: Entry[] = [];
  for (const e of entries.values()) {
    if (
      e.root.isConnected ||
      e.running ||
      e.queued.length > 0 ||
      e.asks.size > 0 ||
      e.approvals.size > 0 ||
      e.attaching
    ) {
      continue;
    }
    if (e.root.childElementCount || e.landed.size || !e.badge) idle.push(e);
  }
  if (idle.length <= MAX_IDLE_ENTRIES) return;
  idle.sort((a, b) => a.lastUsed - b.lastUsed);
  for (const e of idle.slice(0, idle.length - MAX_IDLE_ENTRIES)) {
    e.root.remove();
    e.root.replaceChildren();
    e.landed.clear();
    e.paintCallbacks = [];
    e.userExtras.clear();
    if (!e.badge) entries.delete(e.sessionId);
  }
}

function visible(sessionId: string): boolean {
  return !!sessionId && sessionId === state.sessionId;
}

function canDisplay(e: Entry): boolean {
  if (document.visibilityState === "hidden") return false;
  if (!visible(e.sessionId)) return e.showing && e.root.isConnected;
  return (
    appMode() !== "browser" &&
    !(appMode() === "ide" && document.getElementById("agentSplit")?.classList.contains("ide-agent-hidden"))
  );
}

function titleOf(sessionId: string): string {
  return state.sessions.find((s) => s.sessionId === sessionId)?.title || sessionId.slice(0, 8);
}

function sidebar(sessionId?: string): void {
  if (sessionId) sessionActivityChanged(sessionId);
  else for (const id of entries.keys()) sessionActivityChanged(id);
}

// mount puts the visible session's live rows on screen (after history).
function mount(e: Entry): void {
  // The root may sit in a side-pane tab; the main view takes it back.
  if (!visible(e.sessionId) || !canDisplay(e)) return;
  e.showing = true;
  prepareRows(e);
  if (e.root.childElementCount > 0) {
    dismissGreeting();
  }
  if (e.root.parentElement !== messagesEl) messagesEl.append(e.root);
  repaintLive(e.sessionId);
  trimIdleEntries();
}

// repaintLive catches a turn up after its root is mounted somewhere
// new (the main transcript or a side-pane subagent tab): deltas that
// arrived while it was detached were buffered, not rendered.
export function repaintLive(sessionId: string): void {
  const e = entries.get(sessionId);
  if (!e) return;
  if (e.root.isConnected) e.showing = true;
  if (!canDisplay(e)) return;
  e.showing = true;
  prepareRows(e);
  for (const { view } of e.landed.values()) view.repaint();
  for (const view of e.views.values()) view.repaint();
  for (const { view, turn, user } of e.landed.values()) paintFinishedTurn(e, turn, view, user, turn.error || null);
  e.landed.clear();
  for (const callback of e.paintCallbacks.splice(0)) callback();
}

export function setLiveVisible(sessionId: string, showing: boolean): void {
  const e = entries.get(sessionId);
  if (!e || visible(sessionId)) return;
  e.showing = showing;
  if (showing) repaintLive(sessionId);
}

// Only mounted surfaces materialize rows. Background turns keep their user,
// queue and turn payloads as data until a view explicitly joins them.
function prepareRows(e: Entry): void {
  if (!canDisplay(e)) return;
  for (const item of e.landed.values()) {
    if (!item.user && !item.turn.resume) item.user = createUserRow(e, item.turn);
    const wrapper = item.view.wrapper;
    if (wrapper.parentElement !== e.root) {
      if (item.user) item.user.after(wrapper);
      else e.root.insertBefore(wrapper, firstQueued(e));
    }
  }
  if (e.running) startTurn(e, e.running);
  for (const turn of e.queued) if (!e.users.has(turn.turnId) && !turn.resume) e.root.append(queuedRow(e, turn));
}

// liveBadge is the sidebar indicator for a session.
export function liveBadge(sessionId: string): LiveBadge {
  const e = entries.get(sessionId);
  if (!e) return "";
  if (e.running && (e.approvals.size > 0 || e.awaitingHint)) return "approval";
  if (e.asks.size > 0 && !visible(sessionId)) return "input";
  if (e.running) return "running";
  if (e.queued.length > 0) return "queued";
  return e.badge;
}

// liveActivity provides a concise label for the IDE's session activity list.
export function liveActivity(sessionId: string): string {
  const e = entries.get(sessionId);
  if (!e) return "";
  if (e.running && (e.approvals.size > 0 || e.awaitingHint)) return "Waiting for approval";
  if (e.asks.size) return "Waiting for your answer";
  if (e.running) {
    const labels = [...e.tools.values()];
    return labels[labels.length - 1] ?? PHASE_TEXT[e.phase];
  }
  return e.queued.length ? "Queued" : "";
}

// liveRoot is a session's live rows, for a view other than the main
// one (a subagent's side-pane tab) to show after its history.
export function liveRoot(sessionId: string): HTMLElement {
  return entry(sessionId).root;
}

// detachLiveRoot takes a session's live rows out of whatever view shows them,
// without creating the entry just to remove it.
export function detachLiveRoot(sessionId: string): void {
  const e = entries.get(sessionId);
  if (e) {
    e.showing = false;
    e.root.remove();
  }
}

// settleJobs reconciles a session's visible command cards against the jobs
// the runtime still has running. A shell call reports "running" when it
// detaches, and nothing repaints that snapshot when the process exits, so
// without this the card reads "running in background" indefinitely while
// the running-jobs list (which is polled) is already empty.
async function settleJobs(sessionId: string): Promise<void> {
  let live: Set<string>;
  try {
    live = new Set((await api.runningJobs()).map((job) => job.id));
  } catch {
    return;
  }
  const e = entries.get(sessionId);
  if (!e) {
    if (sessionId === state.sessionId) reopen?.(sessionId);
    return;
  }
  const gone = new Set<string>();
  for (const view of new Set(e.views.values())) {
    for (const id of view.runningJobIDs()) {
      if (!live.has(id)) gone.add(id);
    }
  }
  if (gone.size === 0) return;
  for (const view of new Set(e.views.values())) view.jobFinished([...gone]);
}

export function queuedCount(sessionId: string): number {
  return entries.get(sessionId)?.queued.length ?? 0;
}

export function isBusy(sessionId: string): boolean {
  const e = entries.get(sessionId);
  return !!e && (e.running !== null || e.queued.length > 0);
}

export function runningUserRow(sessionId: string): HTMLElement | null {
  const entry = entries.get(sessionId);
  return entry?.running ? (entry.users.get(entry.running.turnId) ?? null) : null;
}

export function hasRunningTurn(sessionId: string): boolean {
  return !!entries.get(sessionId)?.running;
}

export function runningTurnIndex(sessionId: string): number | undefined {
  return entries.get(sessionId)?.running?.index;
}

// syncComposer shows the visible session's controls: pause and steer
// while it works. Send stays live so a follow-up queues behind the
// running turn; steer adds it to the running turn instead.
export function syncComposer(): void {
  const e = state.sessionId ? entries.get(state.sessionId) : undefined;
  const busy = !!e && e.running !== null;
  state.busy = busy;
  pauseBtn.classList.toggle("hidden", !busy);
  // Only its parent agent gives a subagent work.
  const child = !!state.subagent;
  inputEl.disabled = child;
  inputEl.placeholder = child
    ? "A subagent takes work from its parent agent only"
    : (inputEl.dataset.idlePlaceholder ?? defaultPlaceholder);
  sendBtn.disabled = child;
  sendBtn.classList.remove("hidden");
  sendBtn.title = busy ? "Queue after the running turn" : "Send";
  steerBtn.classList.toggle("hidden", !busy || child);
  paintWorking();
  syncWorktreeChip();
}

function queuedRow(e: Entry, turn: TurnInfo): HTMLElement {
  const { wrapper, textEl } = createTurn("user", turn.display || turn.message, { skill: turn.skill ?? null });
  wrapper.dataset.turnId = turn.turnId;
  wrapper.dataset.queued = "";
  wrapper.classList.add("turn-queued");
  const chip = document.createElement("div");
  chip.className = "queued-chip";
  chip.innerHTML =
    `<span>Queued</span>` +
    `<button type="button" data-cancel-turn="${escapeHtml(turn.turnId)}" title="Remove from the queue" aria-label="Remove queued message">✕</button>`;
  chip.querySelector("button")!.addEventListener("click", () => {
    void api.cancelTurn(turn.turnId).catch((error) => toast(`Could not cancel: ${String(error)}`, "error"));
  });
  textEl.prepend(chip);
  e.users.set(turn.turnId, wrapper);
  mountUserAttachments(wrapper, e.sessionId, turn.attachments);
  return wrapper;
}

function promote(row: HTMLElement): void {
  delete row.dataset.queued;
  row.classList.remove("turn-queued");
  row.querySelector(".queued-chip")?.remove();
}

function newView(e: Entry): TurnView {
  return new TurnView({
    sessionId: e.sessionId,
    harness: isCodexSession(e.sessionId) ? "codex" : "",
    mounted: () => e.root.isConnected && canDisplay(e),
    visible: () => visible(e.sessionId),
    tool: (tool) => onTool(e, tool),
  });
}

function onTool(e: Entry, tool: ToolInfo): void {
  if (tool.status !== "running" && ["shell", "write", "edit"].includes(tool.name) && visible(e.sessionId)) {
    noteToolChange(e.sessionId, e.running ? e.users.get(e.running.turnId) : null, tool.id);
  }
  if (tool.name === "ask") {
    if (tool.status === "running") {
      if (visible(e.sessionId) && !e.attaching) {
        handleAskToolEvent(e.sessionId, tool);
      } else {
        e.asks.set(tool.id, tool);
        sidebar(e.sessionId);
      }
    } else {
      e.asks.delete(tool.id);
      handleAskToolEvent(e.sessionId, tool);
      sidebar(e.sessionId);
    }
  }
  if (tool.name === "todo" && visible(e.sessionId)) {
    handleTodoToolEvent(tool);
  }
}

// hasImage reports whether a row already shows this attachment.
function hasImage(root: HTMLElement, path: string): boolean {
  return Array.from(root.querySelectorAll<HTMLElement>("[data-image-path]")).some(
    (el) => el.dataset.imagePath === path,
  );
}

// startTurn renders a running turn: its user row (a queued bubble is
// promoted in place) and a fresh agent view right after it.
function startTurn(e: Entry, turn: TurnInfo): TurnView {
  e.queued = e.queued.filter((q) => q.turnId !== turn.turnId);
  if (e.running?.turnId !== turn.turnId) {
    e.tools.clear();
    e.approvals.clear();
    e.awaitingHint = !!turn.awaitingApproval;
    e.phase = "thinking";
    e.since = 0;
  }
  e.running = turn;
  let anchor: HTMLElement | null = e.users.get(turn.turnId) ?? null;
  if (anchor) {
    promote(anchor);
  } else if (!turn.resume && canDisplay(e)) {
    anchor = createUserRow(e, turn);
    e.users.set(turn.turnId, anchor);
    e.root.insertBefore(anchor, firstQueued(e));
  }
  if (anchor && canDisplay(e)) mountUserAttachments(anchor, e.sessionId, turn.attachments);
  let view = e.views.get(turn.turnId);
  if (!view) {
    view = newView(e);
    e.views.set(turn.turnId, view);
  }
  if (canDisplay(e) && view.wrapper.parentElement !== e.root) {
    if (anchor) {
      anchor.after(view.wrapper);
    } else {
      e.root.insertBefore(view.wrapper, firstQueued(e));
    }
  }
  return view;
}

function createUserRow(e: Entry, turn: TurnInfo): HTMLElement {
  const row = createTurn("user", turn.display || turn.message, { skill: turn.skill ?? null }).wrapper;
  row.dataset.turnId = turn.turnId;
  if (turn.index !== undefined) row.dataset.turnIndex = String(turn.index);
  e.root.insertBefore(row, firstQueued(e));
  mountUserAttachments(row, e.sessionId, turn.attachments);
  const extra = e.userExtras.get(turn.turnId);
  if (extra?.protection) paintProtection(row, extra.protection);
  if (extra?.attachments) mountUserAttachments(row, e.sessionId, extra.attachments);
  return row;
}

function firstQueued(e: Entry): HTMLElement | null {
  return e.root.querySelector<HTMLElement>(":scope > [data-queued]");
}

function apply(e: Entry, ev: TurnEvent): void {
  const turn = ev.turn;
  switch (ev.event) {
    case "turn/queued": {
      if (!turn || e.finished.has(turn.turnId) || e.running?.turnId === turn.turnId) return;
      if (!e.queued.some((q) => q.turnId === turn.turnId)) {
        e.queued.push(turn);
      }
      if (canDisplay(e) && !e.users.has(turn.turnId) && !turn.resume) {
        e.root.append(queuedRow(e, turn));
      }
      if (visible(e.sessionId)) {
        mount(e);
        followTail();
        syncComposer();
      }
      sidebar(e.sessionId);
      return;
    }
    case "turn/start": {
      if (!turn || e.finished.has(turn.turnId)) return;
      const view = startTurn(e, turn);
      view.lastSeq = Math.max(view.lastSeq, ev.seq || 0);
      if (visible(e.sessionId)) {
        mount(e);
        followTail();
        setStatus("thinking…", "busy");
        syncComposer();
      }
      sidebar(e.sessionId);
      return;
    }
    case "turn/done": {
      if (!turn) return;
      finishTurn(e, turn);
      return;
    }
    case "chat/protection": {
      if (ev.protection) e.userExtras.set(ev.turnId, { ...e.userExtras.get(ev.turnId), protection: ev.protection });
      const row = e.users.get(ev.turnId);
      if (row && ev.protection && canDisplay(e)) paintProtection(row, ev.protection);
      const view = e.views.get(ev.turnId);
      if (view) view.lastSeq = Math.max(view.lastSeq, ev.seq || 0);
      return;
    }
    default: {
      const view = e.views.get(ev.turnId);
      view?.apply(ev);
      if (e.running?.turnId === ev.turnId && track(e, ev)) {
        sidebar(e.sessionId);
        if (visible(e.sessionId)) paintWorking();
      }
    }
  }
}

// track folds a live event into the entry's activity. True when the
// working bar text may have changed.
function track(e: Entry, ev: TurnEvent): boolean {
  switch (ev.event) {
    case "chat/tool": {
      const tool = ev.tool;
      if (!tool) return false;
      if ((tool.name === "write" || tool.name === "edit") && tool.status !== "running") {
        window.dispatchEvent(new Event("paladin:ide-disk-check"));
      }
      if (tool.status === "running") e.tools.set(tool.id, workingLabel(tool));
      else e.tools.delete(tool.id);
      if (e.tools.size === 0) e.phase = "thinking";
      return true;
    }
    case "chat/delta":
      if (e.phase === "writing" && e.tools.size === 0) return false;
      e.phase = "writing";
      return true;
    case "chat/reasoning":
      if (e.phase === "thinking") return false;
      e.phase = "thinking";
      return true;
    case "chat/retry":
      e.phase = "retrying";
      return true;
    case "chat/compact":
      e.phase = "compacting";
      return true;
    case "chat/approval":
      return noteApproval(e, ev.approval);
    case "chat/steer":
      e.phase = "thinking";
      return true;
    case "chat/budget":
      if (visible(e.sessionId)) void syncBudget();
      return false;
    case "chat/usage":
      // One LLM call just billed: move the pill's spend and context fill
      // now, not when the turn ends. The budget chip reads the same
      // moment's ledger (plus a subagent family's), so it moves with the
      // header instead of waiting for turn/done.
      if (visible(e.sessionId)) {
        scheduleUsageRefresh();
        scheduleBudgetRefresh();
      }
      return false;
  }
  return false;
}

// noteApproval keeps the entry's waiting set in step with the cards.
function noteApproval(e: Entry, ap: Approval | undefined): boolean {
  if (!ap?.id) return false;
  e.awaitingHint = false;
  if (ap.state === "pending") e.approvals.set(ap.id, ap);
  else e.approvals.delete(ap.id);
  sidebar(e.sessionId);
  return true;
}

// ticker refreshes the working bar's elapsed time once a second.
let ticker = 0;

// paintWorking shows what the visible session's running turn is doing in
// the Context strip's right-hand slot: a spinner, one short verb and the
// elapsed time. It stays up for the whole turn so a quiet stretch never
// looks like a stall. The plan-mode title goes on the strip's hover text
// because the head row has no room for a second label.
function paintWorking(): void {
  const el = workingStatus();
  const e = state.sessionId ? entries.get(state.sessionId) : undefined;
  const turn = e?.running;
  if (!e || !turn) {
    el.classList.add("hidden");
    el.dataset.phase = "";
    window.clearInterval(ticker);
    ticker = 0;
    showContextBox();
    return;
  }
  if (!e.since) {
    const started = turn.startedAt ? Date.parse(turn.startedAt) : NaN;
    e.since = Number.isFinite(started) ? started : Date.now();
  }
  const labels = [...e.tools.values()];
  const waiting = e.approvals.size > 0 || e.awaitingHint;
  const what = waiting
    ? "Waiting for approval"
    : turn.compact
      ? "Compacting"
      : labels.length
        ? labels[labels.length - 1]
        : PHASE_TEXT[e.phase];
  el.querySelector(".working-what")!.textContent = what;
  el.querySelector(".working-time")!.textContent = formatElapsed(Date.now() - e.since);
  el.classList.remove("hidden");
  el.dataset.phase = waiting ? "approval" : labels.length ? "tool" : e.phase;
  // Hover text keeps the detail the old bar spelled out: the plan-mode
  // verb, how long the turn has run, and what else is in flight.
  const more = labels.length > 1 ? `, ${labels.length - 1} more tool${labels.length > 2 ? "s" : ""}` : "";
  const queued = e.queued.length ? `, ${e.queued.length} queued` : "";
  el.title = `${turn.mode === "plan" ? "Planning" : "Working"}: ${what}${more}${queued} · ${formatElapsed(Date.now() - e.since)}`;
  // The status may be the only reason the strip is up (a folder with no
  // auto-loaded context), so let the strip re-evaluate its visibility.
  showContextBox();
  if (!ticker) {
    ticker = window.setInterval(() => {
      const cur = state.sessionId ? entries.get(state.sessionId) : undefined;
      if (!cur?.running) {
        paintWorking();
        return;
      }
      el.querySelector(".working-time")!.textContent = formatElapsed(Date.now() - cur.since);
    }, 1000);
  }
}

function finishTurn(e: Entry, turn: TurnInfo): void {
  e.finished.add(turn.turnId);
  if (e.finished.size > 64) {
    e.finished.delete(e.finished.values().next().value as string);
  }
  const wasQueued = e.running?.turnId !== turn.turnId;
  e.queued = e.queued.filter((q) => q.turnId !== turn.turnId);
  const shown = visible(e.sessionId);
  if (wasQueued && turn.cancelled) {
    e.users.get(turn.turnId)?.remove();
    e.users.delete(turn.turnId);
    if (shown) syncComposer();
    sidebar(e.sessionId);
    return;
  }
  e.running = null;
  hideLiveChanges(e.sessionId);
  e.tools.clear();
  e.approvals.clear();
  e.awaitingHint = false;
  e.since = 0;
  for (const [id, ask] of e.asks) {
    // A turn that ended cannot still be waiting for an answer.
    handleAskToolEvent(e.sessionId, { ...ask, status: "failed" });
    e.asks.delete(id);
  }
  const view = e.views.get(turn.turnId) ?? newView(e);
  const userRow = e.users.get(turn.turnId) ?? null;
  e.views.delete(turn.turnId);
  e.users.delete(turn.turnId);
  const painting = view.canPaint();
  const failure = view.finish(turn);
  if (painting) paintFinishedTurn(e, turn, view, userRow, failure);
  else e.landed.set(turn.turnId, { view, turn, user: userRow });
  const quiet = turn.cancelled || turn.stopped;
  if (shown) {
    if (canDisplay(e)) void refreshChanges(e.sessionId, userRow);
    e.badge = "";
    if (failure) {
      setStatus(failure, "error");
    } else if (quiet) {
      setStatus("stopped", "ok");
      statusDetailEl.textContent = "STOPPED";
    } else {
      setStatus("ready", "ok");
      statusDetailEl.textContent = "READY";
    }
    syncComposer();
    void refreshUsage();
    scheduleTurnMeta();
  } else if (!quiet && !turn.parentSessionId) {
    e.badge = failure ? "error" : "done";
    toast(`“${titleOf(e.sessionId)}” ${failure ? "failed" : "finished"}`, failure ? "error" : "ok");
  }
  sidebar(e.sessionId);
  scheduleRefreshSessions();
  trimIdleEntries();
}

function paintFinishedTurn(
  e: Entry,
  turn: TurnInfo,
  view: TurnView,
  userRow: HTMLElement | null,
  failure: string | null,
): void {
  const shown = visible(e.sessionId);
  // The turn's working folds into "Worked for …" once it ends cleanly; a
  // stopped or failed turn keeps everything it drew.
  if (view && !failure && !turn.cancelled && !turn.stopped && foldWork(view.wrapper, turn.stats) && shown) followTail();
  if (view && turn.reply) mountLinkCards(view.wrapper, turn.reply);
  if (view && turn.persisted)
    void api
      .sessionImages(e.sessionId, null)
      .then((seen) => {
        const paint = (): void => {
          const userIndex = turn.index ?? seen.latestUser;
          let nextUser = seen.latestUser > userIndex ? seen.latestUser : Infinity;
          for (const row of Array.from(e.root.querySelectorAll<HTMLElement>(":scope > [data-turn-index]"))) {
            const index = Number(row.dataset.turnIndex);
            if (index > userIndex) nextUser = Math.min(nextUser, index);
          }
          for (const image of seen.images) registerImage(e.sessionId, image.path);
          if (userRow) {
            for (const image of seen.images) {
              if (image.index !== userIndex || image.role !== "user") continue;
              if (hasImage(userRow, image.path)) continue;
              mountUserImage(userRow, e.sessionId, image.path, image.name ?? "");
            }
          }
          for (const image of seen.images) {
            if (image.index <= userIndex || image.index >= nextUser || image.role === "user") continue;
            if (hasImage(view.wrapper, image.path)) continue;
            mountImage(foldBody(view.wrapper) ?? view.wrapper, e.sessionId, image.path, "Browser screenshot");
          }
        };
        if (canDisplay(e) && e.root.isConnected) paint();
        else e.paintCallbacks.push(paint);
      })
      .catch(() => {});
  let after = view.wrapper.parentElement ? view.wrapper : userRow;
  if (failure) {
    const err = createTurn("error", failure.startsWith("Error") ? failure : `Error: ${failure}`).wrapper;
    if (view?.wrapper.isConnected || view?.wrapper.parentElement) {
      view.wrapper.after(err);
    } else {
      e.root.insertBefore(err, firstQueued(e));
    }
    after = err;
    if (turn.skill && /not found: skill/i.test(failure)) {
      refreshSkillsCache();
    }
  }
  // The turn's cost closes its rows; queued turns stay below it.
  if (turn.stats) {
    const stats = createTurnStats(turn.stats);
    if (after) after.after(stats);
    else e.root.insertBefore(stats, firstQueued(e));
  }
  // A live row learns its transcript position only when the turn is
  // persisted; that is what lets the changes card attach to it.
  if (turn.index !== undefined && userRow) userRow.dataset.turnIndex = String(turn.index);
  e.userExtras.delete(turn.turnId);
}

// scheduleTurnMeta refreshes the budget, todos and worktree chip once
// per burst; rapid turns and subagents used to fire three RPCs each.
let turnMetaTimer = 0;
function scheduleTurnMeta(): void {
  if (turnMetaTimer) return;
  turnMetaTimer = window.setTimeout(() => {
    turnMetaTimer = 0;
    if (!state.sessionId) return;
    void syncBudget();
    void refreshTodos();
    void refreshWorktreeBar();
  }, 200);
}

// noteSubmitted reconciles a submit reply with the event stream: the
// events normally arrive first, but nothing breaks if they do not.
export function noteSubmitted(info: TurnInfo): void {
  const e = entry(info.sessionId);
  if (e.attaching || e.finished.has(info.turnId)) return;
  if (info.state === "running" && e.running?.turnId !== info.turnId) {
    apply(e, { event: "turn/start", seq: 0, sessionId: info.sessionId, turnId: info.turnId, turn: info });
  } else if (info.state === "queued" && !e.queued.some((q) => q.turnId === info.turnId)) {
    apply(e, { event: "turn/queued", seq: 0, sessionId: info.sessionId, turnId: info.turnId, turn: info });
  }
}

// Show submitted attachments even if the turn event arrived before the reply.
export function showSentAttachments(info: TurnInfo, attachments: api.SessionAttachment[], paths: string[]): void {
  const e = entry(info.sessionId);
  const row = e.users.get(info.turnId);
  const files = paths.map((path) => ({
    id: "",
    name:
      path
        .replace(/[\\/]+$/, "")
        .split(/[\\/]/)
        .pop() || path,
    path,
    size: 0,
    mimeType: "",
  }));
  const all = [...attachments, ...files];
  e.userExtras.set(info.turnId, { ...e.userExtras.get(info.turnId), attachments: all });
  if (row && canDisplay(e)) mountUserAttachments(row, info.sessionId, all);
}

function onEvent(ev: TurnEvent): void {
  if (ev?.event === "host/restarted") {
    void api.startCodexDiscovery().catch((error: unknown) => console.debug("Codex discovery unavailable", error));
    void api.startClaudeDiscovery().catch((error: unknown) => console.debug("Claude discovery unavailable", error));
    void recoverFromRestart();
    return;
  }
  if (ev?.event === "host/failed") {
    toast(ev.message || "The agent host stopped and could not be restarted.", "error");
    return;
  }
  if (ev?.event === "host/resync") {
    void resync();
    return;
  }
  if (ev?.event === "session/refresh") {
    // Something settled while no turn was running (a background command
    // ended): the session's history is read again, which is where an
    // updated command result comes from. Cards are also reconciled against
    // the live job list, because a call's own stored result is the
    // snapshot taken when its command detached and can still say "running".
    if (ev.sessionId && ev.sessionId === state.sessionId) reattach?.(ev.sessionId);
    if (ev.sessionId) void settleJobs(ev.sessionId);
    return;
  }
  if (ev?.event === "sessions/changed") {
    scheduleRefreshSessions();
    return;
  }
  if (ev?.event === "agents/changed") {
    if (ev.agent) onAgentsChanged(ev.agent);
    return;
  }
  if (!ev || typeof ev.sessionId !== "string" || !ev.sessionId) return;
  const e = entry(ev.sessionId);
  if (e.attaching) {
    e.attaching.push(ev);
    return;
  }
  try {
    apply(e, ev);
  } catch (error) {
    console.error("live event failed", ev.event, error);
  }
}

// recoverFromRestart runs after the agent host crashed and was
// restarted: its running and queued turns died with it, so they are
// ended here before re-reading what the new host knows.
async function recoverFromRestart(): Promise<void> {
  for (const e of entries.values()) {
    const dropped = e.queued.length;
    for (const queued of [...e.queued]) {
      finishTurn(e, { ...queued, state: "done", cancelled: true });
    }
    if (e.running) {
      const lost = dropped > 0 ? ` and ${dropped} queued message${dropped === 1 ? " was" : "s were"} dropped` : "";
      finishTurn(e, { ...e.running, state: "done", error: `agent host restarted: this turn was interrupted${lost}` });
    }
  }
  await bootLive();
}

// resyncHooks re-attach views outside the main conversation (the side
// pane's agent tabs) after a resync.
const resyncHooks: (() => void)[] = [];

export function onResync(hook: () => void): void {
  resyncHooks.push(hook);
}

let reopen: ((sessionId: string) => void) | null = null;
// reattach re-reads the visible session's history without reopening it.
let reattach: ((sessionId: string) => void) | null = null;

// resync runs after the host dropped streaming events for a client
// that fell behind: its turns are still alive, so they are re-read
// rather than ended, and the open views re-attach to fetch what was
// missed.
async function resync(): Promise<void> {
  await bootLive();
  if (state.sessionId) reopen?.(state.sessionId);
  for (const hook of resyncHooks) {
    try {
      hook();
    } catch (error) {
      console.error("resync hook failed", error);
    }
  }
}

// beginAttach starts buffering a session's events while its snapshot
// is fetched.
export function beginAttach(sessionId: string): void {
  entry(sessionId).attaching = [];
}

// abortAttach releases the buffer when the snapshot could not be read.
export function abortAttach(sessionId: string): void {
  const e = entry(sessionId);
  const buffered = e.attaching ?? [];
  e.attaching = null;
  for (const ev of buffered) apply(e, ev);
}

// finishAttach rebuilds the live rows from a snapshot (history has
// already been rendered), mounts them, and replays buffered events.
export function finishAttach(sessionId: string, snap: AttachSnapshot): void {
  const e = entry(sessionId);
  e.landed.clear();
  e.paintCallbacks = [];
  const keep: HTMLElement[] = [];
  const live = snap.turn && snap.turn.state === "running" ? snap.turn : null;
  // Rows of turns that already landed in history are dropped.
  for (const [id, view] of e.views) {
    if (!live || live.turnId !== id || live.persisted) {
      e.views.delete(id);
      view.wrapper.remove();
    }
  }
  e.running = live;
  e.approvals.clear();
  e.awaitingHint = false;
  if (live && !live.persisted) {
    for (const ev of snap.events ?? []) {
      if (ev.event === "chat/approval") noteApproval(e, ev.approval);
    }
    let view = e.views.get(live.turnId);
    let user = e.users.get(live.turnId) ?? null;
    if (!live.resume && !user) user = createUserRow(e, live);
    if (!view) {
      if (user) promote(user);
      view = newView(e);
      e.views.set(live.turnId, view);
      for (const ev of snap.events ?? []) {
        view.apply(ev);
      }
      view.lastSeq = Math.max(view.lastSeq, snap.seq);
    }
    if (user) {
      mountUserAttachments(user, sessionId, live.attachments);
      for (const ev of snap.events ?? []) {
        if (ev.event === "chat/protection" && ev.protection) paintProtection(user, ev.protection);
      }
      e.users.set(live.turnId, user);
      keep.push(user);
    }
    keep.push(view.wrapper);
  }
  e.queued = [...(snap.queued ?? [])];
  const users = new Map<string, HTMLElement>();
  if (live && e.users.has(live.turnId)) users.set(live.turnId, e.users.get(live.turnId)!);
  for (const q of e.queued) {
    const row = e.users.get(q.turnId) ?? queuedRow(e, q);
    users.set(q.turnId, row);
    keep.push(row);
  }
  e.users = users;
  e.root.replaceChildren(...keep);
  e.badge = "";
  if (!live) {
    e.asks.clear();
  }
  const buffered = e.attaching ?? [];
  e.attaching = null;
  mount(e);
  const shown = visible(sessionId);
  if (shown && e.root.childElementCount > 0) {
    scrollToBottom();
  }
  for (const ev of buffered) {
    try {
      apply(e, ev);
    } catch (error) {
      console.error("live replay failed", ev.event, error);
    }
  }
  // Questions asked while the session was hidden open now.
  for (const ask of [...e.asks.values()]) {
    e.asks.delete(ask.id);
    handleAskToolEvent(e.sessionId, ask);
  }
  if (shown && e.running) {
    setStatus("thinking…", "busy");
    void refreshChanges(sessionId);
  }
  syncComposer();
  if (shown) renderSessions();
  sidebar(e.sessionId);
}

// clearLanded drops rows of finished turns from the visible session
// (the transcript was cleared by hand).
export function clearLanded(sessionId: string): void {
  const e = entries.get(sessionId);
  if (!e) return;
  e.landed.clear();
  e.paintCallbacks = [];
  const keep = new Set<Node>();
  for (const v of e.views.values()) keep.add(v.wrapper);
  for (const u of e.users.values()) keep.add(u);
  for (const child of Array.from(e.root.children)) {
    if (!keep.has(child)) child.remove();
  }
}

// forgetSession drops a deleted session's live state.
export function forgetSession(sessionId: string): void {
  const e = entries.get(sessionId);
  if (!e) return;
  e.root.remove();
  entries.delete(sessionId);
}

// bootLive learns which turns are already running (the sidecar outlives
// the window) so the sidebar shows them before any session is opened.
export async function bootLive(): Promise<void> {
  let turns: TurnInfo[];
  try {
    turns = await api.listTurns();
  } catch (error) {
    console.warn(`turns failed: ${String(error)}`);
    return;
  }
  for (const t of turns ?? []) {
    const e = entry(t.sessionId);
    if (t.state === "running") {
      if (e.running?.turnId !== t.turnId) e.running = t;
      e.awaitingHint = !!t.awaitingApproval && e.approvals.size === 0;
    } else if (t.state === "queued" && !e.queued.some((q) => q.turnId === t.turnId)) {
      e.queued.push(t);
    }
  }
  sidebar();
}

// initLive subscribes to the event bus once.
export function initLive(open: (sessionId: string) => void, refresh: (sessionId: string) => void): void {
  if (wired) return;
  wired = true;
  reopen = open;
  reattach = refresh;
  const mountMain = (): void => {
    if (state.sessionId) {
      const e = entries.get(state.sessionId);
      if (e) mount(e);
    }
  };
  for (const event of ["paladin:app-mode-changed", "paladin:ide-show-agent", "paladin:ide-toggle-agent"]) {
    window.addEventListener(event, () => queueMicrotask(mountMain));
  }
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "hidden") return;
    if (state.sessionId) {
      const e = entries.get(state.sessionId);
      if (e) mount(e);
    }
    for (const e of entries.values()) if (e.showing && e.root.isConnected) repaintLive(e.sessionId);
  });
  // An answer to an agent's question may have started a turn the view should show.
  window.addEventListener("paladin:turn-submitted", (event) => noteSubmitted((event as CustomEvent<TurnInfo>).detail));
  try {
    api.onAgentEvent(onEvent);
    api.onOpenSessionRequest((id) => open(id));
  } catch (error) {
    console.warn(`live events unavailable: ${String(error)}`);
  }
}

// takePendingOpen opens the session a notification click asked for
// while no window existed.
export async function openPendingSession(open: (sessionId: string) => void): Promise<void> {
  try {
    const id = await api.takePendingOpen();
    if (id) open(id);
  } catch {
    // No bridge support: nothing pending.
  }
}
