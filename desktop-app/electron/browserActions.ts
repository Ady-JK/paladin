import type { Dialog, FrameLocator, Locator, Page } from "@playwright/test";

export type BrowserDialog = Pick<Dialog, "type" | "message" | "defaultValue" | "accept" | "dismiss">;

type Log = { type: string; text: string; time: string };
function safeURL(raw: string): string {
  try {
    const url = new URL(raw);
    url.username = "";
    url.password = "";
    url.search = "";
    url.hash = "";
    return url.href;
  } catch {
    return raw.slice(0, 200);
  }
}

// Bounded, per-page observations. Never collect headers, cookies or request bodies.
export class BrowserPageActivity {
  private readonly console: Log[] = [];
  private readonly network: Log[] = [];
  private dialog: BrowserDialog | null = null;
  private nextDialog: { accept: boolean; text: string } | null = null;
  private interrupt: (() => void) | null = null;

  constructor(
    page: Page,
    private readonly changed: () => void = () => {},
  ) {
    page.on("console", (message) => this.add(this.console, message.type(), message.text()));
    page.on("pageerror", (error) => this.add(this.console, "pageerror", error.message));
    page.on("requestfailed", (request) =>
      this.add(
        this.network,
        "failed",
        `${request.method()} ${safeURL(request.url())}: ${request.failure()?.errorText ?? "failed"}`,
      ),
    );
    page.on("response", (response) =>
      this.add(this.network, String(response.status()), `${response.request().method()} ${safeURL(response.url())}`),
    );
    page.on("dialog", (dialog) => this.receiveDialog(dialog));
  }

  receiveDialog(dialog: BrowserDialog): void {
    if (this.dialog) {
      void dialog.dismiss().catch(() => undefined);
      return;
    }
    const policy = this.nextDialog;
    this.nextDialog = null;
    this.add(this.console, "dialog", `${dialog.type()}: ${dialog.message()}`);
    if (policy) void (policy.accept ? dialog.accept(policy.text) : dialog.dismiss()).catch(() => undefined);
    else {
      this.dialog = dialog;
      this.interrupt?.();
    }
    this.changed();
  }

  close(): void {
    void this.dialog?.dismiss().catch(() => undefined);
    this.dialog = null;
    this.interrupt?.();
  }

  private add(log: Log[], type: string, text: string): void {
    log.push({ type, text: text.slice(0, 2000), time: new Date().toISOString() });
    if (log.length > 100) log.shift();
  }

  pendingDialog(): { type: string; message: string; defaultValue: string } | null {
    const dialog = this.dialog;
    return dialog ? { type: dialog.type(), message: dialog.message(), defaultValue: dialog.defaultValue() } : null;
  }

  diagnostics(): object {
    return { console: [...this.console], network: [...this.network], dialog: this.pendingDialog() };
  }

  async answerDialog(accept: boolean, text: string): Promise<object> {
    const dialog = this.dialog;
    if (!dialog) {
      this.nextDialog = { accept, text };
      return { armed: true, accept };
    }
    await (accept ? dialog.accept(text) : dialog.dismiss());
    this.dialog = null;
    this.changed();
    return { handled: true, accept };
  }

  // A dialog may block a click until the user/agent answers it. Release the
  // session action lane on that event so the next call can inspect and answer.
  async run(action: () => Promise<unknown>): Promise<boolean> {
    if (this.dialog) return false;
    const interrupted = new Promise<false>((resolve) => {
      this.interrupt = () => resolve(false);
    });
    const work = action().then(
      () => true,
      (error: unknown) => {
        if (this.dialog) {
          this.add(this.console, "action", error instanceof Error ? error.message : String(error));
          return false;
        }
        throw error;
      },
    );
    try {
      return await Promise.race([work, interrupted]);
    } finally {
      this.interrupt = null;
    }
  }
}

export function browserRoot(page: Page, framePath: string[] = []): Page | FrameLocator {
  let root: Page | FrameLocator = page;
  for (const selector of framePath) root = root.frameLocator(selector);
  return root;
}

export function browserLocator(
  page: Page,
  req: { framePath?: string[]; role?: string; name?: string; selector?: string },
): Locator {
  const root = browserRoot(page, req.framePath);
  if (req.role) return root.getByRole(req.role as Parameters<Page["getByRole"]>[0], req.name ? { name: req.name } : {});
  if (req.selector) return root.locator(req.selector);
  throw new Error("selector or role is required");
}

export async function browserFrames(page: Page): Promise<object[]> {
  return Promise.all(
    page.frames().map(async (frame) => {
      const path: string[] = [];
      for (let current = frame; current.parentFrame(); current = current.parentFrame()!) {
        const element = await current.frameElement();
        try {
          path.unshift(
            await element.evaluate((raw) => {
              const node = raw as Element;
              if (node.id) return `#${CSS.escape(node.id)}`;
              const frames = Array.from(node.ownerDocument.querySelectorAll("iframe,frame"));
              return `:is(iframe,frame) >> nth=${frames.indexOf(node)}`;
            }),
          );
        } finally {
          await element.dispose();
        }
      }
      return { url: frame.url(), name: frame.name(), frame_path: path };
    }),
  );
}
