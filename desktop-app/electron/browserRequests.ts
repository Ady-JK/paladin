import { type BrowserReply, type BrowserRequest } from "../contracts/browser";

type BrowserOutput = Omit<BrowserReply, "id" | "ok">;

// Same-session actions stay ordered; different sessions run concurrently.
// A settled action releases only its own queue entry. Page/manager teardown
// does not cancel this work; completion belongs to the dispatched action.
export class BrowserRequestQueue {
  private readonly lanes = new Map<string, Promise<void>>();

  constructor(private readonly dispatch: (request: BrowserRequest) => Promise<BrowserOutput>) {}

  execute(request: BrowserRequest): Promise<BrowserReply> {
    const previous = this.lanes.get(request.sessionId) ?? Promise.resolve();
    const work = previous.catch(() => undefined).then(() => this.dispatch(request));
    const tail = work.then(
      () => undefined,
      () => undefined,
    );
    this.lanes.set(request.sessionId, tail);
    void tail.then(() => {
      if (this.lanes.get(request.sessionId) === tail) this.lanes.delete(request.sessionId);
    });
    return work.then(
      (value) => ({ id: request.id, ok: true, ...value }),
      (error: unknown) => ({
        id: request.id,
        ok: false,
        error: error instanceof Error ? error.message : String(error),
      }),
    );
  }
}
