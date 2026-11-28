import type { TurnEvent } from "./types";

// The render backlog is data, compacted like the host's attach snapshot:
// adjacent text deltas merge and a tool/approval keeps only its latest payload.
// It can stay active without a single DOM node or Markdown parse.
export class TurnBuffer {
  private events: TurnEvent[] = [];
  private tools = new Map<string, number>();
  private approvals = new Map<string, number>();

  add(event: TurnEvent): void {
    const ev = { ...event, seq: 0 };
    const last = this.events[this.events.length - 1];
    if (ev.event === "chat/delta" && last?.event === ev.event) {
      last.delta = (last.delta ?? "") + (ev.delta ?? "");
      return;
    }
    if (ev.event === "chat/reasoning" && last?.event === ev.event) {
      last.reasoning = (last.reasoning ?? "") + (ev.reasoning ?? "");
      return;
    }
    const index = ev.tool ? this.tools : ev.approval ? this.approvals : null;
    const id = ev.tool?.id ?? ev.approval?.id;
    const at = id ? index?.get(id) : undefined;
    if (at !== undefined) this.events[at] = ev;
    else {
      if (id) index?.set(id, this.events.length);
      this.events.push(ev);
    }
  }

  take(): TurnEvent[] {
    const events = this.events;
    this.events = [];
    this.tools.clear();
    this.approvals.clear();
    return events;
  }
}
