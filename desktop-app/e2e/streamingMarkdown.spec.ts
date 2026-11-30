import { expect, test } from "@playwright/test";

test.beforeEach(async ({ page }) => {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.goto("/");
  await expect(page.locator("#promptInput")).toBeVisible();
});

test("streamed Markdown matches the full renderer at every chunk boundary", async ({ page }) => {
  const result = await page.evaluate(async () => {
    const module = "/src/features/streamingMarkdown.ts";
    const format = "/src/core/format.ts";
    const { StreamingMarkdown } = await import(module);
    const { renderMarkdown } = await import(format);
    const fixtures = [
      "# Title\n\nA **bold** paragraph with [a link](https://example.com).\n\nNext paragraph.",
      "- one\n\n- two\n  - nested\n\n\n- three\n\nParagraph after a loose list.\n",
      "Before\n\n```ts\nconst x = '<script>';\n\n// blank code line\n```\nAfter.\n\nDone.",
      "a | b\n---|---\n1 | 2\n3 | 4\n\nThe table above is complete.\n",
      "> A quote\n> with $x^2$.\n\nThen $$a\n\n+ b$$ is one formula.\n\nDone.",
      "Price \\$5. Inline `$$` and ``$$`` stay code.\n\nMore text.\n",
      "text ```txt\ninline fence\n```text again\n\n# Heading\n\nEnd",
      "- one\n\n-",
      "# Math $$a\n\nb$$\n\nNext.",
      "# Heading\nA paragraph without a blank line.\n## Another\nMore text.",
      "Intro\n- one\n- two\nParagraph after a list.\n> quote\nOther text.\n",
      "$a```x```$\n\nNext.",
      "Intro\nA | B\n---|---\na|b\nText after a table.\nMore text.",
    ];
    const blocks = [
      "# Heading",
      "text $x$",
      "- one\n\n- two",
      "> quote",
      "a|b\n---|---\nx|y",
      "```js\na\n\nb\n```",
      "$$a\n\nb$$",
      "---",
    ];
    for (let i = 0; i < 32; i++)
      fixtures.push(
        [blocks[i % blocks.length], blocks[(i * 3 + 1) % blocks.length], "End."].join(i % 2 ? "\n" : "\n\n"),
      );
    const failures: string[] = [];
    for (const text of fixtures) {
      for (const size of [1, 7, 31]) {
        const target = document.createElement("div");
        const stream = new StreamingMarkdown(target);
        let source = "";
        for (let at = 0; at < text.length; at += size) {
          const chunk = text.slice(at, at + size);
          source += chunk;
          stream.append(chunk);
          stream.paint();
          const expected = document.createElement("div");
          expected.innerHTML = renderMarkdown(source);
          if (target.innerHTML !== expected.innerHTML) {
            failures.push(JSON.stringify({ source, actual: target.innerHTML, expected: expected.innerHTML }));
            break;
          }
        }
        stream.finish();
        const expected = document.createElement("div");
        expected.innerHTML = renderMarkdown(source);
        if (target.innerHTML !== expected.innerHTML) failures.push(`finish: ${source}`);
      }
    }
    return failures;
  });
  expect(result).toEqual([]);
});

test("a hidden IDE agent pane buffers updates until it is shown", async ({ page }) => {
  await page.evaluate(() => {
    const w = window as any;
    w.__e2eRunTurn = (_params: any, handlers: any) =>
      new Promise((resolve) => {
        w.__stream = { handlers, resolve };
        handlers.onDelta("Initial paragraph.\n\n");
      });
  });
  await page.locator("#promptInput").fill("hold the turn");
  await page.locator("#sendBtn").click();
  await expect(page.locator("#messages")).toContainText("Initial paragraph.");
  await page.locator("#ideModeBtn").click();
  await page.getByRole("button", { name: "Hide agent" }).click();
  await expect(page.locator("#agentMain")).toBeHidden();
  const before = await page.locator("#messages").innerHTML();
  await page.evaluate(() => {
    const h = (window as any).__stream.handlers;
    h.onReasoning("Hidden reasoning.");
    h.onTool({ id: "hidden-read", name: "read", arguments: '{"path":"a.go"}', result: "source", status: "ok" });
    h.onDelta("Buffered reply.");
  });
  // Wait beyond the normal coalesced paint interval while the pane is hidden.
  await page.waitForTimeout(100);
  expect(await page.locator("#messages").innerHTML()).toBe(before);
  await page.getByRole("button", { name: "Show agent" }).click();
  await expect(page.locator("#messages")).toContainText("Buffered reply.");
  await expect(page.locator("#messages .tool-step")).toHaveCount(1);
  await expect(page.locator("#messages .tool-step")).toContainText("a.go");
  await page.evaluate(() =>
    (window as any).__stream.resolve({ reply: "Initial paragraph.\n\nBuffered reply.", stopped: false }),
  );
  await expect(page.locator("#sendBtn")).toBeEnabled();
});

test("a heading stays mounted while the following paragraph streams without blank lines", async ({ page }) => {
  const same = await page.evaluate(async () => {
    const module = "/src/features/streamingMarkdown.ts";
    const { StreamingMarkdown } = await import(module);
    const target = document.createElement("div");
    const stream = new StreamingMarkdown(target);
    stream.append("# Complete heading\n");
    stream.paint();
    const heading = target.firstElementChild;
    for (let i = 0; i < 100; i++) {
      stream.append("word ");
      stream.paint();
    }
    stream.finish();
    return heading === target.firstElementChild;
  });
  expect(same).toBe(true);
});

test("completed blocks keep their DOM and parsing work is limited to the tail", async ({ page }) => {
  const result = await page.evaluate(async () => {
    const module = "/src/features/streamingMarkdown.ts";
    const format = "/src/core/format.ts";
    const { StreamingMarkdown } = await import(module);
    const { renderMarkdown } = await import(format);
    const target = document.createElement("div");
    document.querySelector("#messages")!.append(target);
    let parsed = 0;
    const stream = new StreamingMarkdown(target, (text: string) => {
      parsed += text.length;
      return renderMarkdown(text);
    });
    const paragraph = "Completed paragraph. ".repeat(80) + "\n\n";
    stream.append(paragraph);
    stream.paint();
    const first = target.firstElementChild;
    const before = parsed;
    for (let i = 0; i < 200; i++) {
      stream.append("x");
      stream.paint();
    }
    stream.finish();
    return { same: first === target.firstElementChild, extraParsed: parsed - before, prefix: paragraph.length };
  });
  expect(result.same).toBe(true);
  expect(result.extraParsed).toBeLessThan(25_000);
});

test("a hidden turn keeps data without constructing tool or text DOM", async ({ page }) => {
  const result = await page.evaluate(async () => {
    const module = "/src/features/turnView.ts";
    const { TurnView } = await import(module);
    const create = document.createElement.bind(document);
    let created = 0;
    document.createElement = (...args: Parameters<typeof create>) => {
      created++;
      return create(...args);
    };
    let mounted = false;
    let tools = 0;
    const view = new TurnView({
      sessionId: "hidden-turn",
      visible: () => mounted,
      mounted: () => mounted,
      tool: () => {
        tools++;
      },
    });
    view.apply({ event: "chat/reasoning", seq: 1, reasoning: "Inspecting." });
    for (let i = 0; i < 100; i++)
      view.apply({
        event: "chat/tool",
        seq: i + 2,
        tool: {
          id: "t1",
          name: "shell",
          arguments: '{"command":"echo test"}',
          result: String(i),
          status: i === 99 ? "ok" : "running",
        },
      });
    view.apply({ event: "chat/delta", seq: 102, delta: "Done **safely**." });
    view.finish({ reply: "Done **safely**." });
    const hiddenCreated = created;
    document.createElement = create;
    mounted = true;
    document.querySelector("#messages")!.append(view.wrapper);
    view.repaint();
    return {
      hiddenCreated,
      tools,
      body: view.wrapper.textContent,
      rows: view.wrapper.querySelectorAll(".tool-step").length,
    };
  });
  expect(result.hiddenCreated).toBe(0);
  expect(result.tools).toBe(100);
  expect(result.rows).toBe(1);
  expect(result.body).toContain("Done safely.");
});

test("a background session finishes without building rows and mounts the finished result on demand", async ({
  page,
}) => {
  const result = await page.evaluate(async () => {
    const module = "/src/features/live.ts";
    const { liveRoot, repaintLive } = await import(module);
    const root = liveRoot("background-only");
    const w = window as any;
    const turn = { sessionId: "background-only", turnId: "bg-turn", message: "background work", state: "running" };
    const emit = (event: string, fields: object) =>
      w.__e2eHub.emit({ event, sessionId: turn.sessionId, turnId: turn.turnId, ...fields });
    emit("turn/start", { turn });
    emit("chat/reasoning", { reasoning: "Inspecting hidden work." });
    emit("chat/tool", {
      tool: { id: "read", name: "read", arguments: '{"path":"a.go"}', result: "source", status: "ok" },
    });
    emit("chat/notice", { notice: { kind: "info", text: "A background notice." } });
    emit("chat/delta", { delta: "Finished in the background." });
    const activeRows = root.childElementCount;
    emit("turn/done", {
      turn: {
        ...turn,
        state: "done",
        persisted: true,
        reply: "Finished in the background.",
        stats: { durationMs: 1000, tokens: 20, genMs: 1000 },
      },
    });
    const finishedRows = root.childElementCount;
    document.querySelector("#messages")!.replaceChildren(root);
    repaintLive(turn.sessionId);
    return {
      activeRows,
      finishedRows,
      text: root.textContent,
      fold: root.querySelectorAll(".worked-fold").length,
      tools: root.querySelectorAll(".tool-step").length,
    };
  });
  expect(result.activeRows).toBe(0);
  expect(result.finishedRows).toBe(0);
  expect(result.text).toContain("Finished in the background.");
  expect(result.tools).toBe(1);
  expect(result.fold).toBe(1);
});

test("multiple background completions restore each turn's own images", async ({ page }) => {
  const result = await page.evaluate(async () => {
    const module = "/src/features/live.ts";
    const { liveRoot, repaintLive } = await import(module);
    const w = window as any;
    const invoke = w.paladin.invoke;
    w.paladin.invoke = (method: string, args: any) => {
      if (method === "sessionImages")
        return Promise.resolve({
          latestUser: 3,
          images: [
            { index: 0, role: "user", path: "/first.png" },
            { index: 2, role: "assistant", path: "/first-shot.png" },
            { index: 3, role: "user", path: "/second.png" },
            { index: 5, role: "assistant", path: "/second-shot.png" },
          ],
        });
      return invoke(method, args);
    };
    const root: HTMLElement = liveRoot("background-images");
    for (let i = 0; i < 2; i++) {
      const turn = {
        sessionId: "background-images",
        turnId: `images-${i}`,
        message: `draw ${i}`,
        state: "running",
        index: i * 3,
      };
      const emit = (event: string, fields: object) =>
        w.__e2eHub.emit({ event, sessionId: turn.sessionId, turnId: turn.turnId, ...fields });
      emit("turn/start", { turn });
      emit("chat/delta", { delta: `result ${i}` });
      emit("turn/done", { turn: { ...turn, state: "done", persisted: true, reply: `result ${i}` } });
    }
    document.querySelector("#messages")!.replaceChildren(root);
    repaintLive("background-images");
    await new Promise((resolve) => setTimeout(resolve, 0));
    return Array.from(root.children).map((row) =>
      Array.from(row.querySelectorAll<HTMLElement>("[data-image-path]")).map((image) => image.dataset.imagePath),
    );
  });
  expect(result).toEqual([["/first.png"], ["/first-shot.png"], ["/second.png"], ["/second-shot.png"]]);
});
