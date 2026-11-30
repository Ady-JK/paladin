import fs from "node:fs";
import { validateConnection, type CoreConnection } from "./remote";

type HostProcess = {
  start(): void;
  invoke(method: "ping", params: Record<string, never>, deadlineMs: number): Promise<unknown>;
  stop(graceMs: number): Promise<void>;
};

type CoreHostOptions<Host extends HostProcess> = {
  createHost: (connection: CoreConnection) => Host;
  connectionFile: () => string;
  onChanged: () => void;
};

export class CoreHost<Host extends HostProcess> {
  private selected: CoreConnection;
  private active: Host;
  private candidate: Host | null = null;
  private queue: Promise<void> = Promise.resolve();
  private closed = false;
  private closing: Promise<void> | null = null;

  constructor(
    initial: CoreConnection,
    private readonly options: CoreHostOptions<Host>,
  ) {
    this.selected = initial;
    this.active = options.createHost(initial);
  }

  get connection(): CoreConnection {
    return this.selected;
  }

  get host(): Host {
    return this.active;
  }

  async switchTo(next: CoreConnection): Promise<CoreConnection> {
    const checked = validateConnection(next);
    if (this.closed) throw new Error("core connection is closing");
    // Candidate probing, persistence and handoff share one owner. A later
    // switch must retire the host committed by the preceding switch.
    const result = this.queue.then(() => this.replace(checked));
    this.queue = result.then(
      () => undefined,
      () => undefined,
    );
    return result;
  }

  close(graceMs: number): Promise<void> {
    if (this.closing) return this.closing;
    this.closed = true;
    const candidate = this.candidate;
    const active = this.active;
    const queued = this.queue;
    // Stop an in-flight probe so it cannot hold shutdown until its deadline.
    // Closed admission also makes queued switches fail before creating hosts.
    // Publish the shared completion before calling a host's stop method, which
    // may synchronously reenter application shutdown.
    this.closing = Promise.resolve().then(async () => {
      const stopCandidate = async (): Promise<void> => {
        if (candidate) await this.discardCandidate(candidate);
      };
      const stopActive = async (): Promise<void> => {
        await active.stop(graceMs);
      };
      const results = await Promise.allSettled([stopCandidate(), stopActive(), queued]);
      const errors: unknown[] = [];
      for (const result of results) if (result.status === "rejected") errors.push(result.reason);
      if (errors.length === 1) throw errors[0];
      if (errors.length > 1) throw Object.assign(new Error("core hosts failed to stop"), { errors });
    });
    return this.closing;
  }

  private async replace(checked: CoreConnection): Promise<CoreConnection> {
    if (this.closed) throw new Error("core connection is closing");
    // Cleanup failure must not let the next request overwrite a host that is
    // still owned here. Retire it before creating another candidate.
    if (this.candidate) {
      await this.discardCandidate(this.candidate);
      if (this.closed) throw new Error("core connection is closing");
    }
    const candidate = this.options.createHost(checked);
    this.candidate = candidate;
    try {
      candidate.start();
      const ping = await candidate.invoke("ping", {}, 12_000);
      if (!ping || typeof ping !== "object" || (ping as { ok?: unknown }).ok !== true) {
        throw new Error("remote core did not answer ping");
      }
      if (this.closed) throw new Error("core connection is closing");
      const file = this.options.connectionFile();
      const pending = `${file}.tmp`;
      fs.writeFileSync(pending, JSON.stringify(checked), { mode: 0o600 });
      fs.renameSync(pending, file);
      await this.active.stop(10_000);
      if (this.closed) throw new Error("core connection is closing");
      this.selected = checked;
      this.active = candidate;
      this.candidate = null;
      this.options.onChanged();
      return checked;
    } catch (error) {
      if (this.candidate === candidate) {
        await this.discardCandidate(candidate);
      }
      throw error;
    }
  }

  private async discardCandidate(candidate: Host): Promise<void> {
    await candidate.stop(1_000);
    if (this.candidate === candidate) this.candidate = null;
  }
}
