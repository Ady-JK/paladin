import { _electron as electron, expect, test, type ElectronApplication } from "@playwright/test";
import fs from "node:fs";
import { createServer } from "node:http";
import os from "node:os";
import path from "node:path";
import { type PaladinBridge } from "../contracts/desktopBridge";
import { seedNativeProvider } from "./nativeCatalog";

type RecordedEvent = {
  event?: string;
  delta?: string;
  reasoning?: string;
  seq?: number;
  tool?: { name: string };
  turn?: { error?: string };
};
type BridgeWindow = Window & { paladin: PaladinBridge; hostEvents: RecordedEvent[] };

test("native streaming delivers reasoning, text and tools in order before completion", async () => {
  test.setTimeout(60_000);
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "paladin-host-events-"));
  const workspace = path.join(root, "workspace");
  fs.mkdirSync(workspace);
  fs.writeFileSync(path.join(workspace, "sample.txt"), "Local fixture content.\n");
  let requests = 0;
  const toolReplies: { role: string; tool_call_id?: string; content?: unknown }[] = [];
  const server = createServer((request, response) => {
    // No user configuration or network model is used by this test.
    request.resume();
    if (request.method === "GET" && request.url === "/v1/models") {
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify({ data: [{ id: "stream-fixture" }] }));
      return;
    }
    if (request.method !== "POST" || request.url !== "/v1/chat/completions") {
      response.writeHead(404).end();
      return;
    }
    let body = "";
    request.setEncoding("utf8");
    request.on("data", (chunk: string) => (body += chunk));
    request.on("end", () => {
      const payload = JSON.parse(body) as { messages: typeof toolReplies };
      toolReplies.push(...payload.messages.filter((message) => message.role === "tool"));
      response.setHeader("Content-Type", "text/event-stream");
      const chunk = (delta: unknown): string => `data: ${JSON.stringify({ choices: [{ delta }] })}\n\n`;
      requests++;
      if (requests === 1) {
        response.end(
          chunk({ reasoning_content: "Inspecting " }) +
            chunk({ reasoning_content: "the fixture." }) +
            chunk({ content: "Before " }) +
            chunk({ content: "the read.\n\n" }) +
            chunk({
              tool_calls: [
                {
                  index: 0,
                  id: "fixture-read",
                  type: "function",
                  function: {
                    name: "read",
                    arguments: JSON.stringify({ path: path.join(workspace, "sample.txt"), reason: "Check fixture" }),
                  },
                },
                {
                  index: 1,
                  id: "fixture-browser",
                  type: "function",
                  function: {
                    name: "browser",
                    arguments: JSON.stringify({ action: "tabs", reason: "Check the session's browser tabs" }),
                  },
                },
              ],
            }) +
            "data: [DONE]\n\n",
        );
      } else {
        response.end(chunk({ content: "After " }) + chunk({ content: "the read." }) + "data: [DONE]\n\n");
      }
    });
  });
  let app: ElectronApplication | undefined;
  try {
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(0, "127.0.0.1", () => {
        server.off("error", reject);
        resolve();
      });
    });
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("Local model did not bind a TCP port");
    seedNativeProvider(path.join(root, "data"), `http://127.0.0.1:${address.port}/v1`);
    app = await electron.launch({
      args: [".", `--user-data-dir=${path.join(root, "profile")}`, "--disable-gpu"],
      cwd: path.resolve(__dirname, ".."),
      env: {
        ...process.env,
        PALADIN_DATA_DIR: path.join(root, "data"),
        PALADIN_KEYSTORE: "memory",
        PALADIN_SNAPSHOTS: "off",
        PALADIN_CODEX_BIN: path.join(root, "missing-codex"),
        PALADIN_CLAUDE_BIN: path.join(root, "missing-claude"),
        ELECTRON_START_URL: "http://localhost:5173",
      },
    });
    const page = await app.firstWindow();
    await expect(page.locator("#promptInput")).toBeVisible();
    await page.evaluate(
      async ({ workspace, port }) => {
        const { paladin } = window as unknown as BridgeWindow;
        await paladin.invoke("addProvider", {
          name: "local-stream",
          apiUrl: `http://127.0.0.1:${port}/v1`,
          apiKey: "local-test-only",
          apiType: "openai",
        });
        await paladin.invoke("setDefaultProvider", { name: "local-stream" });
        await paladin.invoke("setWorkspace", { path: workspace });
      },
      { workspace, port: address.port },
    );
    await page.reload();
    await expect(page.locator("#modelSelectLabel")).toHaveText("stream-fixture");
    await page.evaluate(() => {
      const native = window as unknown as BridgeWindow;
      native.hostEvents = [];
      native.paladin.onEvent!((message) => {
        if (typeof message === "object" && message !== null) native.hostEvents.push(message);
      });
    });
    await page.locator("#promptInput").fill("Read the local fixture and report back.");
    await page.locator("#sendBtn").click();
    await expect(page.locator("#messages")).toContainText("After the read.");
    await expect(page.locator("#sendBtn")).toBeEnabled();
    const events = await page.evaluate(() => (window as unknown as BridgeWindow).hostEvents);
    const done = events.findIndex((event) => event.event === "turn/done");
    const tool = events.findIndex((event) => event.event === "chat/tool" && event.tool?.name === "read");
    const reasoning = events.filter((event) => event.event === "chat/reasoning");
    const text = events.filter((event) => event.event === "chat/delta");
    expect(requests).toBe(2);
    const browserReply = toolReplies.find((reply) => reply.tool_call_id === "fixture-browser");
    expect(typeof browserReply?.content).toBe("string");
    expect(JSON.parse(browserReply!.content as string)).toEqual({ tabs: [], control: "agent" });
    expect(events.some((event) => event.event === "browser/request")).toBe(false);
    const browserTool = events.findIndex((event) => event.event === "chat/tool" && event.tool?.name === "browser");
    expect(browserTool).toBeGreaterThan(-1);
    expect(browserTool).toBeLessThan(done);
    expect(events[done]?.turn?.error).toBeFalsy();
    expect(reasoning.map((event) => event.reasoning).join("")).toBe("Inspecting the fixture.");
    expect(text.map((event) => event.delta).join("")).toBe("Before the read.\n\nAfter the read.");
    expect(tool).toBeGreaterThan(events.findIndex((event) => event.event === "chat/delta"));
    expect(
      events
        .slice(0, tool)
        .filter((event) => event.event === "chat/delta")
        .map((event) => event.delta)
        .join(""),
    ).toBe("Before the read.\n\n");
    expect(done).toBeGreaterThan(tool);
    expect(
      events.slice(done + 1).some((event) => ["chat/delta", "chat/reasoning", "chat/tool"].includes(event.event ?? "")),
    ).toBe(false);
    const sequenced = events.flatMap((event) => (typeof event.seq === "number" ? [event.seq] : []));
    expect(sequenced).toEqual([...new Set(sequenced)].sort((a, b) => a - b));
    await expect(page.locator("#messages")).toContainText("Before the read.");
    await expect(page.locator("#messages .tool-step").filter({ hasText: "sample.txt" })).toHaveAttribute(
      "data-status",
      "ok",
    );
    await expect(page.locator("#messages .tool-step").filter({ hasText: "browser tabs" })).toHaveAttribute(
      "data-status",
      "ok",
    );
  } finally {
    try {
      await app?.close();
    } finally {
      try {
        if (server.listening) {
          await new Promise<void>((resolve, reject) => {
            server.close((error) => (error ? reject(error) : resolve()));
            server.closeAllConnections();
          });
        }
      } finally {
        fs.rmSync(root, { recursive: true, force: true });
      }
    }
  }
});
