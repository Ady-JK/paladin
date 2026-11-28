import { expect, test } from "@playwright/test";
import { showSidebar } from "./drawer";

test.beforeEach(async ({ page }) => {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.goto("/");
  await expect(page.locator("#promptInput")).toBeVisible();
});

for (const harness of ["codex", "", "claude"]) {
  test(`${harness || "Paladin"} interleaved thinking and tools live and in history`, async ({ page }) => {
    await page.evaluate(async (harness) => {
      const turnModule = "/src/features/turnView.ts";
      const { TurnView } = await import(turnModule);
      const view = new TurnView({ sessionId: "render-test", harness, visible: () => true, tool: () => {} });
      document.querySelector("#messages")!.replaceChildren(view.wrapper);
      for (let i = 0; i < 2; i++) {
        view.apply({ event: "chat/reasoning", reasoning: `Thinking ${i}.` });
        view.apply({
          event: "chat/tool",
          tool: {
            id: `t${i}`,
            name: "shell",
            arguments: '{"command":"pwd"}',
            result: "ok",
            status: i ? "failed" : "ok",
          },
        });
      }
      (window as any).__renderView = view;
    }, harness);
    const groups = page.locator("#messages .codex-work");
    await expect(groups).toHaveCount(harness === "codex" ? 1 : 0);
    if (harness === "codex") {
      await expect(groups.locator(":scope > summary")).toContainText("2 tools");
      await expect(groups.locator(":scope > summary")).toContainText("1 failed");
      await groups.locator(":scope > summary").click();
      await expect(groups.locator(".think-block")).toHaveCount(2);
      await expect(groups.locator(".tool-run")).toHaveCount(2);
    }
    await page.evaluate(() => {
      const view = (window as any).__renderView;
      view.apply({ event: "chat/delta", delta: "Progress update." });
      view.apply({ event: "chat/reasoning", reasoning: "Next step." });
      view.apply({ event: "chat/tool", tool: { id: "t2", name: "read", arguments: "{}", result: "ok", status: "ok" } });
      view.apply({ event: "chat/delta", delta: "Done." });
      view.finish({ reply: "Done." });
    });
    await expect(groups).toHaveCount(harness === "codex" ? 2 : 0);
    await expect(page.locator("#messages .agent-text").filter({ hasText: "Progress update." })).toBeVisible();
    await page.evaluate(async (harness) => {
      const stateModule = "/src/core/state.ts";
      const historyModule = "/src/features/sessions/history.ts";
      const { state } = await import(stateModule);
      state.sessionId = "render-test";
      state.harness = harness;
      const { buildHistory } = await import(historyModule);
      const root = document.querySelector("#messages")!;
      root.replaceChildren();
      buildHistory(
        root,
        [
          { role: "assistant", kind: "thinking", content: "First thought." },
          { role: "tool", name: "shell", arguments: "{}", content: "ok" },
          { role: "assistant", kind: "thinking", content: "Second thought." },
          { role: "tool", name: "read", arguments: "{}", content: "ok" },
          { role: "assistant", content: "Done." },
        ],
        false,
      );
    }, harness);
    await expect(groups).toHaveCount(harness === "codex" ? 1 : 0);
    await expect(page.locator("#messages .worked-fold .think-block")).toHaveCount(2);
  });
}

test("generated images load separately and stay outside both folds live and after reload", async ({ page }) => {
  await page.evaluate(async () => {
    const module = "/src/features/turnView.ts";
    const { TurnView } = await import(module);
    const view = new TurnView({ sessionId: "image-test", harness: "codex", visible: () => true, tool: () => {} });
    document.querySelector("#messages")!.replaceChildren(view.wrapper);
    view.apply({ event: "chat/reasoning", reasoning: "Drawing." });
    for (let i = 0; i < 2; i++) {
      const tool = {
        id: `img${i}`,
        name: "image_generation",
        arguments: '{"prompt":"Draw a landscape"}',
        status: "running",
        result: "",
      };
      view.apply({ event: "chat/tool", tool });
      const done = {
        ...tool,
        status: "ok",
        result: JSON.stringify({ status: "completed", saved_path: `/tmp/generated-${i}.png` }),
      };
      view.apply({ event: "chat/tool", tool: done });
      view.apply({ event: "chat/tool", tool: done });
    }
    view.apply({ event: "chat/delta", delta: "Here they are." });
    view.finish({ reply: "Here they are." });
    const foldModule = "/src/features/workedFold.ts";
    const { foldWork } = await import(foldModule);
    foldWork(view.wrapper);
  });
  const images = page.locator("#messages .generated-image img");
  await expect(images).toHaveCount(2);
  for (const image of await images.all()) {
    await expect(image).toBeVisible();
    await expect.poll(() => image.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBeGreaterThan(0);
  }
  await expect(page.locator(".worked-body .generated-image, .codex-work .generated-image")).toHaveCount(0);
  await images.first().click();
  await expect(page.locator("#sessionImageViewer")).toBeVisible();
  await page.keyboard.press("Escape");
  await page.evaluate(async () => {
    const module = "/src/features/sessions/history.ts";
    const stateModule = "/src/core/state.ts";
    const { state } = await import(stateModule);
    state.sessionId = "image-test";
    state.harness = "codex";
    const { buildHistory } = await import(module);
    const root = document.querySelector("#messages")!;
    root.replaceChildren();
    buildHistory(
      root,
      [
        { role: "assistant", kind: "thinking", content: "Drawing." },
        ...[0, 1].map((i) => ({
          role: "tool",
          name: "image_generation",
          arguments: "{}",
          content: JSON.stringify({ status: "completed", saved_path: `/tmp/generated-${i}.png` }),
        })),
        { role: "assistant", content: "Here they are." },
      ],
      false,
      "image-test",
    );
  });
  await expect(images).toHaveCount(2);
  await expect(page.locator(".worked-body .generated-image, .codex-work .generated-image")).toHaveCount(0);
  await expect(images.first()).toBeVisible();
});

test("website references are compact wrapping links and still open a web tab", async ({ page }) => {
  await page.evaluate(async () => {
    (window as any).paladin.shell.openExternal = async (url: string) => {
      (window as any).__e2eExternalPages = [url];
    };
    const module = "/src/features/chatView.ts";
    const { mountLinkCards } = await import(module);
    mountLinkCards(
      document.querySelector("#messages"),
      "https://www.electronjs.org https://v2.tauri.app https://wails.io https://v3.tauri.app",
    );
  });
  const links = page.locator(".session-link-card");
  await expect(links).toHaveCount(4);
  for (const link of await links.all()) {
    expect((await link.boundingBox())!.height).toBeLessThan(40);
    await expect(link).not.toContainText("Website");
  }
  await expect(links.first()).toHaveAttribute("title", "https://www.electronjs.org/");
  await links.first().click();
  expect(await page.evaluate(() => (window as any).__e2eExternalPages)).toContain("https://www.electronjs.org/");
});

test("a Codex session routes mixed work and image deliverables through the live UI", async ({ page }, testInfo) => {
  await showSidebar(page);
  await page.click("#newSessionBtn");
  await page.click("#sessionStartCodexBtn");
  await page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 600;
    canvas.height = 260;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = "#203136";
    ctx.fillRect(0, 0, 600, 260);
    ctx.fillStyle = "#c5e59a";
    ctx.font = "28px sans-serif";
    ctx.fillText("Generated preview", 36, 140);
    const data = canvas.toDataURL();
    const bridge = (window as any).paladin;
    const invoke = bridge.invoke.bind(bridge);
    bridge.invoke = (method: string, args: unknown) =>
      method === "sessionImage" ? Promise.resolve(data) : invoke(method, args);
    (window as any).__e2eRunTurn = async (_params: unknown, handlers: any) => {
      handlers.onReasoning("Inspecting the workspace.");
      handlers.onTool({ id: "t1", name: "shell", arguments: '{"command":"pwd"}', result: "ok", status: "ok" });
      handlers.onReasoning("Checking the rendering path.");
      handlers.onTool({ id: "t2", name: "read", arguments: '{"path":"view.ts"}', result: "ok", status: "ok" });
      handlers.onTool({
        id: "img1",
        name: "image_generation",
        arguments: '{"prompt":"Preview"}',
        result: '{"status":"completed","saved_path":"/tmp/preview.png"}',
        status: "ok",
      });
      await new Promise<void>((resolve) => ((window as any).__release = resolve));
      handlers.onDelta("Your preview is ready. See https://www.electronjs.org and https://v2.tauri.app");
      return {
        reply: "Your preview is ready. See https://www.electronjs.org and https://v2.tauri.app",
        stats: { durationMs: 12000, tokens: 40, genMs: 3000 },
      };
    };
  });
  await page.fill("#promptInput", "Create a preview");
  await page.click("#sendBtn");
  await expect(page.locator("#messages .codex-work")).toHaveCount(1);
  await expect(page.locator("#messages .generated-image img")).toBeVisible();
  await expect(page.locator("#messages .generated-image img")).toBeInViewport();
  await page.screenshot({ path: testInfo.outputPath("codex-live-work.png"), animations: "disabled" });
  await page.evaluate(() => (window as any).__release());
  await expect(page.locator("#messages .worked-fold")).toHaveCount(1);
  await expect(page.locator("#messages .generated-image img")).toBeVisible();
  await expect(page.locator(".worked-body .generated-image")).toHaveCount(0);
  await expect(page.locator(".session-links .session-link-card")).toHaveCount(2);
  await page.screenshot({ path: testInfo.outputPath("codex-finished-preview.png") });
});

test("Codex approval stays outside nested work and subsequent work starts a new group", async ({ page }) => {
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.evaluate(async () => {
    const module = "/src/features/turnView.ts";
    const { TurnView } = await import(module);
    const view = new TurnView({ sessionId: "approval-test", harness: "codex", visible: () => true, tool: () => {} });
    document.querySelector("#messages")!.replaceChildren(view.wrapper);
    view.apply({ event: "chat/reasoning", reasoning: "Run the command." });
    view.apply({
      event: "chat/tool",
      tool: { id: "c1", name: "shell", arguments: "{}", result: "", status: "running" },
    });
    view.apply({ event: "chat/reasoning", reasoning: "One more thought." });
    view.apply({
      event: "chat/approval",
      approval: {
        id: "c1",
        tool: "shell",
        kind: "shell",
        command: "echo test",
        reasons: [],
        choices: ["once", "deny"],
        state: "pending",
      },
    });
    view.apply({ event: "chat/reasoning", reasoning: "Continue." });
  });
  await expect(page.locator("#messages .approval-card")).toBeVisible();
  await expect(page.locator(".codex-work .approval-card")).toHaveCount(0);
  await expect(page.locator("#messages .codex-work")).toHaveCount(2);
  expect(errors).toEqual([]);
});

test("a completed image survives an interrupted turn and unreadable files keep a useful fallback", async ({ page }) => {
  await page.evaluate(async () => {
    const module = "/src/features/turnView.ts";
    const { TurnView } = await import(module);
    const bridge = (window as any).paladin;
    const invoke = bridge.invoke.bind(bridge);
    bridge.invoke = (method: string, args: any) =>
      method === "sessionImage" && args.path === "/tmp/missing.png"
        ? Promise.reject(new Error("missing"))
        : invoke(method, args);
    const root = document.querySelector("#messages")!;
    root.replaceChildren();
    for (const name of ["available", "missing"]) {
      const view = new TurnView({
        sessionId: "image-error-test",
        harness: "codex",
        visible: () => true,
        tool: () => {},
      });
      root.append(view.wrapper);
      view.apply({
        event: "chat/tool",
        tool: {
          id: name,
          name: "image_generation",
          arguments: "{}",
          result: JSON.stringify({ status: "completed", saved_path: `/tmp/${name}.png` }),
          status: "ok",
        },
      });
      view.finish({ error: "Interrupted" });
    }
  });
  await expect(page.locator("#messages .generated-image")).toHaveCount(2);
  await expect(page.locator("#messages .generated-image img")).toBeVisible();
  await expect(page.locator("#messages .generated-image-unavailable")).toContainText("Image preview unavailable");
  await expect(page.locator("#messages .worked-fold")).toHaveCount(0);
});
