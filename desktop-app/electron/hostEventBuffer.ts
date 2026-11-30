import { type HostMessage } from "./sidecar";

type StreamMessage = HostMessage & { delta?: string; reasoning?: string };
const STREAM_FLUSH_MS = 16;

// One buffer belongs to the app, not a window: delivery resolves the current
// renderer. Only adjacent fragments merge; tool and lifecycle events must
// follow every text fragment that preceded them on the host's JSONL stream.
export class HostEventBuffer {
  private queue: StreamMessage[] = [];
  private timer: NodeJS.Timeout | null = null;

  constructor(private readonly deliver: (message: HostMessage) => void) {}

  push(message: HostMessage): void {
    if (message.event !== "chat/delta" && message.event !== "chat/reasoning") {
      this.flush();
      this.deliver(message);
      return;
    }
    const next = message as StreamMessage;
    const field = next.event === "chat/delta" ? "delta" : "reasoning";
    const last = this.queue[this.queue.length - 1];
    if (last && last.event === next.event && last.sessionId === next.sessionId && last.turnId === next.turnId) {
      const before = typeof last[field] === "string" ? last[field] : "";
      const more = typeof next[field] === "string" ? next[field] : "";
      last[field] = before + more;
      last.seq = next.seq;
    } else {
      this.queue.push({ ...next });
    }
    if (!this.timer) this.timer = setTimeout(() => this.flush(), STREAM_FLUSH_MS);
  }

  flush(): void {
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    // Release the batch before delivery: a callback can queue another event.
    const queued = this.queue;
    this.queue = [];
    for (const message of queued) this.deliver(message);
  }
}
