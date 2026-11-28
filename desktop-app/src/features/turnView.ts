// turnView.ts retains one turn's event state independently of its lazy
// renderer. Hidden sessions advance without building DOM and catch up
// when mounted.

import { escapeHtml, renderMarkdown, renderText, tryParseJson } from "../core/format";
import { TurnBuffer } from "../core/turnBuffer";
import type {
  Approval,
  BudgetNotice,
  HookNote,
  TurnNotice,
  CompactionInfo,
  RetryInfo,
  SteerInfo,
  ToolInfo,
  TurnEvent,
  TurnInfo,
} from "../core/types";
import { setStatus } from "../ui/status";
import {
  compactionText,
  createCompactionDivider,
  createRetryNotice,
  createTurn,
  followTail,
  paintDividerSummary,
  retryText,
  setDividerLabel,
} from "./chatView";
import { createFindingsCard, paintFindings } from "./findings";
import { createVisualCard, updateVisualCard } from "./visuals";
import { createQuestionCard, paintQuestionCard } from "../adapters/agentQuestion";

// CARD_TOOLS draw their call as a card of its own in the flow instead
// of a row in the tool group.
const CARD_TOOLS: Record<
  string,
  { create: (sessionId: string, tool: ToolInfo) => HTMLElement; paint: (card: HTMLElement, tool: ToolInfo) => void }
> = {
  report_findings: { create: createFindingsCard, paint: paintFindings },
  visual: { create: (_sessionId, tool) => createVisualCard(tool), paint: updateVisualCard },
  // A question the agent asked without stopping its work: a form, not a row.
  agent_question: { create: createQuestionCard, paint: paintQuestionCard },
};
import { ToolRun } from "./toolRun";
import { createApprovalCard, focusApproval, paintApproval } from "./approvals";
import { formatUsd } from "./usage";
import { icon } from "../icons";
import { thinkingLabel } from "./thinking";
import { CodexWorkGroup } from "../adapters/codex/workGroup";
import { createGeneratedImage, updateGeneratedImage } from "../adapters/codex/generatedImage";
import { StreamingMarkdown } from "./streamingMarkdown";

export interface TurnViewHooks {
  // visible reports whether this turn's session is on screen.
  visible(): boolean;
  // tool sees every tool event (ask/todo routing lives with the caller).
  tool(tool: ToolInfo): void;
  // sessionId answers this turn's approval cards.
  sessionId: string;
  harness?: string;
  mounted?(): boolean;
}

const SEGMENT_CLASS = "md agent-text";
// Coalesce changing-tail Markdown paints; 50ms still reads as live text.
const SEGMENT_PAINT_MS = 50;

// Own the event state independently of the mounted renderer. Hidden work is
// reduced to a compact backlog; accessing the wrapper is an explicit mount.
export class TurnView {
  lastSeq = 0;
  private renderer: TurnRenderer | null = null;
  private readonly pending = new TurnBuffer();
  private readonly toolState = new Map<string, ToolInfo>();
  private completed: TurnInfo | null = null;

  constructor(private readonly hooks: TurnViewHooks) {}

  get wrapper(): HTMLElement {
    this.renderer ??= new TurnRenderer({ ...this.hooks, tool: () => {} });
    return this.renderer.wrapper;
  }

  canPaint(): boolean {
    return (
      !!this.renderer?.wrapper.isConnected && (this.hooks.mounted?.() ?? true) && document.visibilityState !== "hidden"
    );
  }

  apply(ev: TurnEvent): boolean {
    if (ev.seq && ev.seq <= this.lastSeq) return false;
    if (ev.seq) this.lastSeq = ev.seq;
    if (ev.tool) {
      this.toolState.set(ev.tool.id, ev.tool);
      this.hooks.tool(ev.tool);
    }
    this.pending.add(ev);
    if (this.canPaint()) this.flush();
    return true;
  }

  repaint(): void {
    if (!this.canPaint()) return;
    const renderer = this.renderer!;
    this.flush();
    if (this.completed) {
      renderer.finish(this.completed);
      this.completed = null;
    }
    renderer.repaint();
  }

  private flush(): void {
    for (const event of this.pending.take()) this.renderer!.apply(event);
  }

  finish(turn: TurnInfo): string | null {
    if (this.canPaint()) {
      this.repaint();
      return this.renderer!.finish(turn);
    }
    this.completed = turn;
    return turn.error || null;
  }

  runningJobIDs(): string[] {
    const ids: string[] = [];
    for (const tool of this.toolState.values()) {
      if (tool.name !== "shell" || tool.status === "running") continue;
      const result = tryParseJson(tool.result);
      if (result?.status === "running" && typeof result.job_id === "string") ids.push(result.job_id);
    }
    return ids;
  }

  jobFinished(jobIDs: readonly string[]): void {
    const gone = new Set(jobIDs);
    for (const [id, tool] of this.toolState) {
      if (tool.name !== "shell") continue;
      const result = tryParseJson(tool.result);
      if (result?.status !== "running" || typeof result.job_id !== "string" || !gone.has(result.job_id)) continue;
      const next = { ...tool, result: JSON.stringify({ ...result, status: "done", finished: true }) };
      this.toolState.set(id, next);
      this.pending.add({ event: "chat/tool", tool: next } as TurnEvent);
    }
    this.repaint();
  }
}

class TurnRenderer {
  readonly wrapper: HTMLElement;
  // lastSeq is the newest event applied; older or repeated events (a
  // re-attach replay overlapping the live stream) are ignored.
  lastSeq = 0;
  private readonly container: HTMLElement;
  private segEl: HTMLElement;
  private markdown: StreamingMarkdown;
  private segment = "";
  private reply = "";
  private readonly tools = new Map<string, ToolRun>();
  private readonly cards = new Map<string, HTMLElement>();
  // run is the open group of consecutive calls; text closes it.
  private run: ToolRun | null = null;
  private work: CodexWorkGroup | null = null;
  private readonly workOwners = new Map<string, CodexWorkGroup>();
  private retryNotice: HTMLElement | null = null;
  private divider: HTMLElement | null = null;
  private paintQueued = false;
  private paintTimer = 0;
  // dirty means the streamed text changed while this turn was detached;
  // repaint() renders it once the view is mounted again.
  private dirty = false;
  private thinkDirty = false;
  private readonly approvals = new Map<string, HTMLElement>();
  private readonly approvalState = new Map<string, Approval>();
  // think is the open thinking block; answer text or a tool closes it.
  private think: { el: HTMLDetailsElement; text: string; started: number; queued: boolean } | null = null;

  constructor(private readonly hooks: TurnViewHooks) {
    const { wrapper, textEl } = createTurn("agent", "");
    this.wrapper = wrapper;
    this.container = textEl.parentElement!;
    this.segEl = textEl;
    this.markdown = new StreamingMarkdown(textEl);
    textEl.innerHTML = `<span class="thinking-ph">thinking…</span>`;
  }

  // apply routes one chat/* event; false when it was stale.
  apply(ev: TurnEvent): boolean {
    if (ev.seq && ev.seq <= this.lastSeq) {
      return false;
    }
    if (ev.seq) {
      this.lastSeq = ev.seq;
    }
    switch (ev.event) {
      case "chat/delta":
        if (typeof ev.delta === "string") this.delta(ev.delta);
        break;
      case "chat/reasoning":
        if (typeof ev.reasoning === "string") this.reasoning(ev.reasoning);
        break;
      case "chat/thinkingDropped":
        if (ev.thinkingDropped) this.thinkingDropped(ev.thinkingDropped);
        break;
      case "chat/tool":
        if (ev.tool) this.tool(ev.tool);
        break;
      case "chat/retry":
        if (ev.retry) this.retry(ev.retry);
        break;
      case "chat/compact":
        if (ev.compaction) this.compact(ev.compaction);
        break;
      case "chat/approval":
        if (ev.approval) this.approval(ev.approval);
        break;
      case "chat/steer":
        if (ev.steer) this.steer(ev.steer);
        break;
      case "chat/budget":
        if (ev.budget) this.budget(ev.budget);
        break;
      case "chat/hook":
        if (ev.hook) this.hook(ev.hook);
        break;
      case "chat/notice":
        if (ev.notice) this.notice(ev.notice);
        break;
      default:
        return false;
    }
    return true;
  }

  private status(text: string): void {
    if (this.hooks.visible()) {
      setStatus(text, "busy");
    }
  }

  private mounted(): boolean {
    return this.wrapper.isConnected && (this.hooks.mounted?.() ?? true) && document.visibilityState !== "hidden";
  }

  private tail(): void {
    if (this.hooks.visible() && this.wrapper.isConnected) {
      followTail();
    }
  }

  // flushSegment paints the open text segment now, before a tool row or
  // divider starts a new one; a paint still queued for the next frame
  // would otherwise land in the new, empty segment and drop this text.
  private flushSegment(): void {
    this.stopPaintTimer();
    this.markdown.finish();
    this.dirty = false;
  }

  private stopPaintTimer(): void {
    this.paintQueued = false;
    if (this.paintTimer) {
      window.clearTimeout(this.paintTimer);
      this.paintTimer = 0;
    }
  }

  // schedulePaint coalesces a burst of deltas into one markdown pass.
  // While detached there is nothing to paint: mark the turn dirty and
  // let repaint() catch up when it is mounted again. Re-parsing the
  // whole message per token (what this used to do) made background
  // subagents pay for text nobody was looking at.
  private schedulePaint(): void {
    if (!this.mounted()) {
      this.dirty = true;
      return;
    }
    if (this.paintQueued) {
      return;
    }
    this.paintQueued = true;
    this.paintTimer = window.setTimeout(() => {
      this.paintQueued = false;
      this.paintTimer = 0;
      if (this.mounted()) {
        this.dirty = false;
        this.markdown.paint();
        this.tail();
      } else {
        this.dirty = true;
      }
    }, SEGMENT_PAINT_MS);
  }

  // repaint renders whatever streamed in while the turn was detached.
  repaint(): void {
    if (!this.mounted()) {
      return;
    }
    const pending = this.paintQueued;
    if (pending) {
      this.stopPaintTimer();
    }
    if (this.dirty || pending) {
      this.dirty = false;
      this.markdown.paint();
    }
    if (this.thinkDirty && this.think) {
      this.thinkDirty = false;
      paintThinking(this.think.el, this.think.text);
    }
    this.tail();
  }

  private newSegment(after: Node): HTMLElement {
    const el = document.createElement("div");
    el.className = SEGMENT_CLASS;
    this.markdown = new StreamingMarkdown(el);
    this.container.insertBefore(el, after.nextSibling);
    return el;
  }

  // A retry notice lives until the round makes progress or the turn ends.
  private dropRetry(): boolean {
    if (!this.retryNotice) {
      return false;
    }
    this.retryNotice.remove();
    this.retryNotice = null;
    return true;
  }

  private clearRetry(): void {
    if (this.dropRetry()) {
      this.status("thinking…");
    }
  }

  private delta(text: string): void {
    this.clearRetry();
    if (text.trim()) {
      this.endThinking();
    }
    this.reply += text;
    this.segment += text;
    this.markdown.append(text);
    if (this.segment.trim()) {
      this.run = null;
      this.work = null;
    }
    this.schedulePaint();
  }

  private tool(tool: ToolInfo): void {
    this.clearRetry();
    this.endThinking();
    this.hooks.tool(tool);
    if (this.hooks.harness === "codex" && tool.name === "image_generation") {
      const existing = this.cards.get(tool.id);
      if (existing) updateGeneratedImage(this.hooks.sessionId, existing, tool);
      else {
        const card = createGeneratedImage(this.hooks.sessionId, tool);
        this.cards.set(tool.id, card);
        this.insertBlock(card);
      }
      this.tail();
      return;
    }
    if (CARD_TOOLS[tool.name]) {
      this.card(tool);
      return;
    }
    const owner = this.tools.get(tool.id);
    if (owner) {
      owner.upsert(tool);
      this.workOwners.get(tool.id)?.update(tool);
    } else if (this.run) {
      this.run.upsert(tool);
      this.tools.set(tool.id, this.run);
      if (this.work) {
        this.work.update(tool);
        this.workOwners.set(tool.id, this.work);
      }
    } else {
      this.flushSegment();
      const run = new ToolRun();
      run.upsert(tool);
      const after = this.placeWork(run.el);
      if (this.work) {
        this.work.update(tool);
        this.workOwners.set(tool.id, this.work);
      }
      this.tools.set(tool.id, run);
      this.run = run;
      this.segment = "";
      this.segEl = this.newSegment(after);
    }
    this.tail();
  }

  // its own card in the flow (it closes the open tool group), updated in
  // place.
  private card(tool: ToolInfo): void {
    const kind = CARD_TOOLS[tool.name];
    let card = this.cards.get(tool.id);
    if (card) {
      kind.paint(card, tool);
    } else {
      this.flushSegment();
      card = kind.create(this.hooks.sessionId, tool);
      this.cards.set(tool.id, card);
      this.container.insertBefore(card, this.segEl.nextSibling);
      this.segment = "";
      this.segEl = this.newSegment(card);
      this.run = null;
      this.work = null;
    }
    this.tail();
  }

  // approval places the card right under the call it gates (or at the
  // end of the text so far) and later updates it in place.
  private approval(ap: Approval): void {
    this.clearRetry();
    this.endThinking();
    this.approvalState.set(ap.id, ap);
    let card = this.approvals.get(ap.id);
    if (card) {
      paintApproval(card, ap);
    } else {
      card = createApprovalCard(this.hooks.sessionId, ap);
      this.approvals.set(ap.id, card);
      const owner = this.tools.get(ap.id);
      if (owner) {
        const work = this.workOwners.get(ap.id);
        const block = work?.el ?? owner.el;
        this.container.insertBefore(card, block.nextSibling);
        if (work) {
          this.run = null;
          this.work = null;
        }
      } else {
        this.flushSegment();
        this.container.insertBefore(card, this.segEl.nextSibling);
        this.segment = "";
        this.segEl = this.newSegment(card);
        this.run = null;
        this.work = null;
      }
    }
    if (ap.state === "pending" && this.hooks.visible() && this.wrapper.isConnected) {
      focusApproval(card);
    }
    this.tail();
  }

  // insertBlock puts a block after the text so far; later text and tool
  // rows stream below it.
  private insertBlock(el: HTMLElement): void {
    this.clearRetry();
    this.endThinking();
    this.flushSegment();
    this.run = null;
    this.work = null;
    this.container.insertBefore(el, this.segEl.nextSibling);
    this.segment = "";
    this.segEl = this.newSegment(el);
    this.tail();
  }

  private placeWork(el: HTMLElement): HTMLElement {
    if (this.hooks.harness !== "codex") {
      this.container.insertBefore(el, this.segEl.nextSibling);
      return el;
    }
    if (!this.work) {
      this.work = new CodexWorkGroup();
      this.container.insertBefore(this.work.el, this.segEl.nextSibling);
    }
    this.work.body.append(el);
    return this.work.el;
  }

  // reasoning streams the model's thinking into an open block; the first
  // piece after answer text or a tool starts a new one.
  private reasoning(text: string): void {
    if (!this.think) {
      const el = createThinkingBlock("", true);
      this.clearRetry();
      this.flushSegment();
      this.run = null;
      const after = this.placeWork(el);
      this.work?.thought(true);
      this.segment = "";
      this.segEl = this.newSegment(after);
      this.think = { el, text: "", started: Date.now(), queued: false };
    }
    const think = this.think;
    think.text += text;
    if (!this.mounted()) {
      this.thinkDirty = true;
      return;
    }
    if (think.queued) return;
    think.queued = true;
    // The same cadence as the reply text: repainting a long reasoning block
    // every frame costs more than anyone can read.
    window.setTimeout(() => {
      think.queued = false;
      if (this.think === think) {
        if (!this.mounted()) {
          this.thinkDirty = true;
          return;
        }
        this.thinkDirty = false;
        paintThinking(think.el, think.text);
        this.tail();
      }
    }, SEGMENT_PAINT_MS);
  }

  // endThinking folds the open block away once the model moves on.
  private endThinking(): void {
    const think = this.think;
    if (!think) return;
    this.think = null;
    this.work?.endThought();
    settleThinking(think.el, think.text, Date.now() - think.started);
  }

  private thinkingDropped(level: string): void {
    const el = document.createElement("div");
    el.className = "chat-notice think-notice";
    el.dataset.notice = "thinking";
    el.setAttribute("role", "status");
    el.textContent = `The provider rejected the "${thinkingLabel(level)}" thinking level, so this model runs with its default thinking. Pick another level to try again.`;
    this.insertBlock(el);
  }

  // A steer is the user's own message joining the running turn.
  private steer(info: SteerInfo): void {
    const el = document.createElement("div");
    el.className = "steer-bubble";
    el.innerHTML = `<span class="steer-label">Steered</span><div class="steer-text">${renderText(info.display || info.message)}</div>`;
    this.insertBlock(el);
  }

  private budget(info: BudgetNotice): void {
    const el = document.createElement("div");
    el.className = "chat-notice budget-notice";
    el.dataset.notice = "budget";
    el.dataset.state = info.state;
    el.setAttribute("role", "status");
    el.innerHTML = escapeHtml(budgetText(info));
    this.insertBlock(el);
  }

  // A hook row is a quiet one-liner; the command is in the tooltip.
  private hook(note: HookNote): void {
    const el = document.createElement("div");
    el.className = "hook-row";
    el.dataset.outcome = note.outcome;
    el.title = note.command;
    el.innerHTML =
      `<span class="hook-ico">${icon("zap", "h-3 w-3")}</span>` +
      `<span class="hook-label">${escapeHtml(note.event)} hook ${escapeHtml(HOOK_VERB[note.outcome] ?? note.outcome)}</span>` +
      (note.message ? `<span class="hook-msg">${escapeHtml(note.message)}</span>` : "");
    this.insertBlock(el);
  }

  private notice(note: TurnNotice): void {
    const el = document.createElement("div");
    el.className = "notice-row";
    el.dataset.kind = note.kind;
    el.innerHTML =
      `<span class="notice-ico">${icon(note.kind === "info" ? "zap" : "warning", "h-3 w-3")}</span>` +
      `<span class="notice-text">${escapeHtml(note.text)}</span>`;
    this.insertBlock(el);
  }

  private retry(info: RetryInfo): void {
    if (!this.retryNotice) {
      this.retryNotice = createRetryNotice();
      this.container.insertBefore(this.retryNotice, this.segEl.nextSibling);
    }
    this.retryNotice.textContent = retryText(info);
    this.status(`retrying (attempt ${info.attempt}/${info.max})…`);
    this.tail();
  }

  // Compaction gets a divider in the turn; the done event carries the
  // summary so the user sees what was kept, later text streams below.
  private compact(info: CompactionInfo): void {
    this.clearRetry();
    if (info.phase === "start" || !this.divider) {
      this.flushSegment();
      this.run = null;
      this.work = null;
      this.divider = createCompactionDivider(compactionText(info), info.summary);
      this.container.insertBefore(this.divider, this.segEl.nextSibling);
      this.segment = "";
      this.segEl = this.newSegment(this.divider);
    } else {
      setDividerLabel(this.divider, compactionText(info));
      if (info.summary) paintDividerSummary(this.divider, info.summary);
    }
    if (info.phase === "start") {
      this.status("compacting context…");
    } else {
      this.status("thinking…");
      this.divider = null;
    }
    this.tail();
  }

  // finish settles the turn. A failed turn returns the reason so the
  // caller can place an error row after it.
  finish(turn: TurnInfo): string | null {
    this.dropRetry();
    this.endThinking();
    // A finished turn cannot still be waiting on the user.
    for (const [id, ap] of this.approvalState) {
      const card = this.approvals.get(id);
      if (card && ap.state === "pending") paintApproval(card, { ...ap, state: "denied", decision: "interrupted" });
    }
    if (this.paintQueued || this.dirty) {
      this.flushSegment();
    }
    if (turn.error) {
      if (!this.reply.trim() && this.tools.size === 0 && this.cards.size === 0 && this.approvals.size === 0) {
        this.wrapper.remove();
      } else if (!this.reply.trim()) {
        this.segEl.innerHTML = `<span class="turn-muted">interrupted — the tool calls above already ran</span>`;
      }
      return turn.error;
    }
    if (!this.reply) {
      this.reply = turn.reply || "";
      this.segment = this.reply;
      this.markdown.append(this.segment);
      this.markdown.finish();
    }
    this.tail();
    return null;
  }
}

// createThinkingBlock builds a "Thinking" disclosure: open while it
// streams, folded once settled (history rows start settled).
export function createThinkingBlock(text: string, streaming: boolean): HTMLDetailsElement {
  const el = document.createElement("details");
  el.className = "think-block";
  el.innerHTML =
    `<summary><span class="think-block-ico">${icon("zap-line", "h-3 w-3")}</span>` +
    `<span class="think-title"></span><span class="think-time"></span>` +
    `<span class="think-caret">${icon("chevron-right", "h-3 w-3")}</span></summary>` +
    `<div class="think-body"></div>`;
  if (streaming) {
    el.open = true;
    el.dataset.state = "streaming";
    el.querySelector(".think-title")!.textContent = "Thinking";
    paintThinking(el, text);
  } else {
    settleThinking(el, text, 0);
  }
  return el;
}

function paintThinking(el: HTMLElement, text: string): void {
  el.querySelector(".think-body")!.textContent = text;
}

function settleThinking(el: HTMLDetailsElement, text: string, ms: number): void {
  el.dataset.state = "done";
  el.open = false;
  el.querySelector(".think-title")!.textContent = "Thought";
  const secs = Math.round(ms / 1000);
  el.querySelector(".think-time")!.textContent = secs >= 1 ? `for ${secs}s` : "";
  el.querySelector(".think-body")!.innerHTML = renderMarkdown(text);
}

const HOOK_VERB: Record<string, string> = {
  blocked: "blocked",
  context: "added context",
  error: "failed",
  stopped: "stopped the turn",
  message: "says",
};

// budgetText words a chat/budget notice.
function budgetText(b: BudgetNotice): string {
  if (b.state === "unknownCost") {
    return `The ${formatUsd(b.limit)} limit counts tracked cost only, and this provider reports none, so it isn't enforced; the agent keeps going.`;
  }
  if (b.state === "spendIncomplete") {
    return `This session has incomplete usage or pricing records, so tracked spend is at least ${formatUsd(b.spent)} of ${formatUsd(b.limit)}. The limit is checked against that lower bound, so real spend may be higher.`;
  }
  if (b.ended) {
    return `Budget reached: ${formatUsd(b.spent)} of ${formatUsd(b.limit)} tracked spend, so this message was not sent to the model. Raise the budget to continue.`;
  }
  return `Budget reached: ${formatUsd(b.spent)} of ${formatUsd(b.limit)} tracked spend. Tools are off; the agent is writing a summary of what's done and what's left.`;
}
