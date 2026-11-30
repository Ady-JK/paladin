// Opt-in real agent-host -> LiteLLM -> browser -> model integration. Uses only
// an isolated fixture workspace and inherits the proxy key without logging it.
import { spawn } from "node:child_process";
import { mkdtemp, mkdir, writeFile, readFile } from "node:fs/promises";
import { createInterface } from "node:readline";
import os from "node:os";
import path from "node:path";
import type { BrowserManager, BrowserRequest } from "./browser";

export async function browserLiveCheck(browsers: BrowserManager, url: string): Promise<void> {
  const key = process.env.LITELLM_MASTER_KEY;
  if (!key) throw new Error("LITELLM_MASTER_KEY is required for the browser live check");
  const root = await mkdtemp(path.join(os.tmpdir(), "paladin-browser-live-"));
  const workspace = path.join(root, "workspace");
  await mkdir(workspace);
  const upload = path.join(workspace, "fixture.txt");
  await writeFile(upload, "upload fixture");
  const child = spawn(path.resolve(__dirname, "../../core/bin/agent-host"), [], {
    env: {
      ...process.env,
      PALADIN_DATA_DIR: path.join(root, "data"),
      PALADIN_KEYSTORE: "memory",
      PALADIN_SNAPSHOTS: "off",
    },
    stdio: ["pipe", "pipe", "ignore"],
  });
  const pending = new Map<number, { resolve: (value: unknown) => void; reject: (error: Error) => void }>();
  let next = 0;
  const actions: string[] = [];
  let downloaded = "";
  let finish: (turn: { error?: string; reply?: string }) => void = () => {};
  const done = new Promise<{ error?: string; reply?: string }>((resolve) => {
    finish = resolve;
  });
  const rpc = (method: string, params: unknown): Promise<unknown> => {
    const id = ++next;
    return new Promise((resolve, reject) => {
      pending.set(id, { resolve, reject });
      child.stdin.write(JSON.stringify({ id, method, params }) + "\n");
    });
  };
  const lines = createInterface({ input: child.stdout });
  lines.on("line", (line) => {
    const message = JSON.parse(line) as {
      id?: number;
      ok?: boolean;
      result?: unknown;
      error?: string;
      event?: string;
      turn?: { error?: string; reply?: string };
      tool?: { name: string; arguments: string; result: string; status: string };
    };
    if (message.event === "browser/request") {
      const request = message as unknown as BrowserRequest;
      actions.push(request.action);
      void browsers
        .execute(request)
        .then((reply) => rpc("browserReply", reply))
        .catch(() => child.kill());
    } else if (message.event === "chat/tool" && message.tool?.name === "browser" && message.tool.status === "ok") {
      try {
        if (JSON.parse(message.tool.arguments).action === "download")
          downloaded = String(JSON.parse(message.tool.result).path ?? "");
      } catch {
        /* a streamed partial result */
      }
    } else if (message.event === "turn/done" && message.turn) finish(message.turn);
    else if (message.id) {
      const waiter = pending.get(message.id);
      if (!waiter) return;
      pending.delete(message.id);
      if (message.ok) waiter.resolve(message.result);
      else waiter.reject(new Error("Live sidecar RPC failed: " + String(message.error ?? "unknown")));
    }
  });
  child.once("exit", () => {
    for (const waiter of pending.values()) waiter.reject(new Error("Live sidecar exited"));
  });
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    await rpc("updateProvider", {
      name: "litellm",
      apiUrl: "http://localhost:4000/v1",
      apiType: "openai",
      apiKey: key,
    });
    await rpc("setDefaultProvider", { name: "litellm" });
    await rpc("refreshProviders", { name: "litellm" });
    const session = (await rpc("openSession", { cwd: workspace })) as { sessionId: string };
    await rpc("submitChat", {
      sessionId: session.sessionId,
      cwd: workspace,
      provider: "litellm",
      model: "claude-haiku-4-5-20251001",
      message: `Use only the browser tool for this integration test. Open ${url}. Inspect frames and fill the textbox named Frame name in #content-frame with LiteLLM Browser; check Accept in that iframe. Upload ${upload} into #upload, then verify the text in #upload-result. Click #download, inspect downloads until completed, and use download to save its bytes. Capture a screenshot and inspect diagnostics. Do not use shell, edit or any other tool. Do not click Prompt or Open popup. Keep this tab open. Finish with exactly BROWSER_LIVE_OK.`,
    });
    const turn = await Promise.race([
      done,
      new Promise<never>((_resolve, reject) => {
        timer = setTimeout(() => reject(new Error("Live browser test exceeded three minutes")), 180000);
      }),
    ]);
    if (turn.error || !turn.reply?.includes("BROWSER_LIVE_OK"))
      throw new Error(
        `Live browser task did not complete: ${(turn.error ?? "unexpected final reply").split(key).join("[redacted]").slice(0, 1200)}; actions=${actions.join(",")}`,
      );
    for (const action of ["open", "frames", "fill", "check", "upload", "download", "screenshot", "diagnostics"])
      if (!actions.includes(action)) throw new Error(`Live agent did not exercise ${action}`);
    const frame = await browsers.execute({
      event: "browser/request",
      id: "verify-live-frame",
      sessionId: session.sessionId,
      action: "snapshot",
      framePath: ["#content-frame"],
    });
    if (
      !frame.ok ||
      !JSON.stringify(frame.result).includes("LiteLLM Browser") ||
      !JSON.stringify(frame.result).includes("checked")
    )
      throw new Error("Live agent's iframe work was not present in the page");
    if (
      !downloaded.startsWith(path.join(root, "data") + path.sep) ||
      (await readFile(downloaded, "utf8")) !== "download fixture"
    )
      throw new Error("Live download did not persist the expected bytes in the session");
    console.log(
      `[browser smoke] LIVE PASS: LiteLLM Haiku, ${actions.length} browser calls, iframe/form/upload/download/screenshot/diagnostics verified`,
    );
  } finally {
    if (timer) clearTimeout(timer);
    lines.close();
    child.stdin.end();
    const kill = setTimeout(() => child.kill("SIGKILL"), 5000);
    kill.unref();
    child.once("exit", () => clearTimeout(kill));
  }
}
