import { expect, test } from "@playwright/test";

import { showPane, addToPane } from "./modes";

test.beforeEach(async ({ page }) => {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.goto("/");
  await page.fill("#promptInput", "start");
  await page.press("#promptInput", "Enter");
  await expect(page.locator("#messages")).toContainText("start");
  // The app opens in tabs layout; these specs describe the pane beside the
  // conversation, which is the split.
  await showPane(page);
});

test("a session opens a local browser beside its conversation", async ({ page }) => {
  await addToPane(page, "chat");
  await page.evaluate(() =>
    (window as any).__e2eHub.emit({
      event: "browser/opened",
      sessionId: (window as any).__e2eSubmits[0].sessionId,
      url: "http://localhost:8080",
    }),
  );
  const pane = page.locator("#sidePane");
  await expect(pane).toBeVisible();
  await expect(pane.locator(".pane-browser")).toBeVisible();
  await expect(page.locator("#paneTabs .pane-tab[data-browser]")).toContainText("Agent browser");
  await expect(pane.locator(".browser-status")).toContainText("separate from your personal browser");
  await pane.locator(".browser-url").fill("http://127.0.0.1:8080");
  await pane.locator(".browser-open").click();
  await expect.poll(() => page.evaluate(() => (window as any).__e2eBrowserOpens?.length ?? 0)).toBe(1);
  expect(await page.evaluate(() => (window as any).__e2eBrowserOpens[0].url)).toBe("http://127.0.0.1:8080");
  await expect.poll(() => page.evaluate(() => (window as any).__e2eBrowserVisible)).toBeTruthy();
});

test("agent browser event opens the pane and keeps the URL", async ({ page }) => {
  await page.evaluate(() =>
    (window as any).__e2eHub.emit({
      event: "browser/opened",
      sessionId: (window as any).__e2eSubmits[0].sessionId,
      url: "http://localhost:8080",
    }),
  );
  await expect(page.locator("#sidePane .pane-browser")).toBeVisible();
  await expect(page.locator("#sidePane .browser-url")).toHaveValue("http://localhost:8080");
});

test("a failed picker reset reports the error and leaves the button usable", async ({ page }) => {
  await page.evaluate(() => {
    const w = window as any;
    w.paladin.browser.cancelPick = () => Promise.reject(new Error("picker unavailable"));
    w.__e2eHub.emit({
      event: "browser/opened",
      sessionId: w.__e2eSubmits[0].sessionId,
      url: "http://localhost:8080",
    });
  });
  await page.getByRole("button", { name: "Comment on elements" }).click();
  await expect(page.locator(".browser-status")).toContainText("picker unavailable");
  await expect(page.getByRole("button", { name: "Comment on elements" })).toHaveAttribute("aria-pressed", "false");
});

test("page annotations hand off saved comments without a separate comment panel", async ({ page }) => {
  await addToPane(page, "chat");
  // The agent's local browser owns the pane; Pass to agent needs the pane.
  await expect(page.locator("#sidePane")).toBeVisible();
  await page.evaluate(() =>
    (window as any).__e2eHub.emit({
      event: "browser/opened",
      sessionId: (window as any).__e2eSubmits[0].sessionId,
      url: "http://localhost:8080",
    }),
  );
  await page.locator(".browser-url").fill("http://127.0.0.1:8080");
  await page.locator(".browser-open").click();
  await page.locator("#promptInput").fill("Please polish this screen.");

  await page.getByRole("button", { name: "Comment on elements" }).click();
  await expect(page.locator(".browser-review")).toHaveCount(0);
  await page.evaluate(() => {
    const sessionId = (window as any).__e2eSubmits[0].sessionId;
    (window as any).__e2eBrowserNotes = [
      {
        id: "first",
        url: "http://127.0.0.1:8080",
        selector: "main > button:nth-of-type(2)",
        tag: "button",
        label: "Save",
        text: "Save",
        comment: "Make this action more prominent",
        color: 0,
      },
    ];
    (window as any).__e2eHub.emit({ event: "browser/annotations", sessionId, count: 1 });
  });
  await page.locator(".browser-url").fill("http://127.0.0.1:8080/settings");
  await page.locator(".browser-open").click();
  await page.evaluate(() => {
    const sessionId = (window as any).__e2eSubmits[0].sessionId;
    (window as any).__e2eBrowserNotes.push({
      id: "second",
      url: "http://127.0.0.1:8080/settings",
      selector: "#theme-toggle",
      tag: "input",
      label: "Dark mode",
      text: "",
      comment: "Move this switch into the header",
      color: 1,
    });
    (window as any).__e2eHub.emit({ event: "browser/annotations", sessionId, count: 2 });
  });
  await expect(page.getByRole("button", { name: "Pass to agent" })).toBeEnabled();
  await page.getByRole("button", { name: "Pass to agent" }).click();

  await expect(page.locator("#promptInput")).toBeVisible();
  await expect(page.locator("#promptInput")).toHaveValue(
    /Please polish this screen\.[\s\S]*main > button:nth-of-type\(2\)[\s\S]*Make this action more prominent[\s\S]*127\.0\.0\.1:8080\/settings[\s\S]*#theme-toggle[\s\S]*Move this switch into the header/,
  );
  expect(await page.evaluate(() => (window as any).__e2eSubmits.length)).toBe(1);
});

test("agent browser activity reopens its tab when the pane is closed", async ({ page }) => {
  const sessionId = await page.evaluate(() => (window as any).__e2eSubmits[0].sessionId);
  await page.evaluate(
    (id) => (window as any).__e2eHub.emit({ event: "browser/opened", sessionId: id, url: "http://localhost:8080" }),
    sessionId,
  );
  await expect(page.locator("#sidePane .pane-browser")).toBeVisible();
  // Closing the pane leaves the conversation whole; activity brings the page back.
  await page.locator("#paneCloseBtn").click();
  await expect(page.locator("#sidePane")).toBeHidden();
  await page.evaluate(
    (id) => (window as any).__e2eHub.emit({ event: "browser/activity", sessionId: id, url: "http://localhost:8080" }),
    sessionId,
  );
  await expect(page.locator("#sidePane .pane-browser")).toBeVisible();
  await expect(page.locator("#paneTabs [data-browser]")).toBeVisible();
});

test("background agent browsing is indicated in its chat without switching chats", async ({ page }) => {
  await page.addInitScript(() => {
    (window as any).__e2eExtraSessions = [
      {
        sessionId: "background-chat",
        cwd: "/home/tester/project",
        title: "Background chat",
        createdAt: 1,
        messageCount: 1,
      },
    ];
  });
  await page.reload();
  await page.fill("#promptInput", "start");
  await page.press("#promptInput", "Enter");
  await page.evaluate(() =>
    (window as any).__e2eHub.emit({
      event: "browser/opened",
      sessionId: "background-chat",
      url: "http://localhost:8080",
    }),
  );
  await page.locator("#agentTab").click();
  const row = page.locator(".session-row").filter({ has: page.locator('[data-session="background-chat"]') });
  await expect(row.locator('[aria-label="Agent browser open"]')).toBeVisible();
  await expect(page.locator("#sidePane .pane-browser")).toHaveCount(0);
  await row.locator('[data-session="background-chat"]').click();
  await expect(page.locator('#paneTabs [data-browser="background-chat"]')).toBeVisible();
});

test("agent browser tabs, viewport, diagnostics and handoff controls route to the selected session", async ({
  page,
}) => {
  await page.evaluate(() => {
    const w = window as any;
    const sessionId = w.__e2eSubmits[0].sessionId;
    w.__browserActions = [];
    w.paladin.browser.action = async (id: string, args: any) => {
      w.__browserActions.push({ sessionId: id, ...args });
      return { console: [{ type: "log", text: "fixture console" }], network: [] };
    };
    w.paladin.browser.control = async (id: string, control: string) => {
      w.__browserActions.push({ sessionId: id, control });
      w.__e2eHub.emit({ event: "browser/control", sessionId: id, control });
      return true;
    };
    w.__e2eHub.emit({
      event: "browser/opened",
      sessionId,
      url: "http://localhost:8080",
      tabs: [
        { id: "tab-1", title: "Local app", url: "http://localhost:8080", active: true },
        { id: "tab-2", title: "Preview", url: "http://localhost:8080/preview", active: false },
      ],
    });
  });
  const pane = page.locator(".pane-browser");
  await pane.getByRole("tab", { name: "Preview" }).click();
  await pane.getByRole("button", { name: "Take control", exact: true }).click();
  await expect(pane.getByRole("button", { name: "Return to agent", exact: true })).toBeVisible();
  await pane.getByRole("button", { name: "Return to agent", exact: true }).click();
  await pane.getByRole("combobox", { name: "Browser viewport" }).selectOption("390,844");
  await pane.getByRole("button", { name: "Console & network" }).click();
  await expect(pane.locator(".browser-diagnostics")).toContainText("fixture console");
  await expect(pane.locator(".browser-diagnostic-row")).toHaveCount(1);
  const actions = await page.evaluate(() => (window as any).__browserActions);
  expect(actions).toEqual(
    expect.arrayContaining([
      expect.objectContaining({ action: "switch_tab", tabId: "tab-2" }),
      expect.objectContaining({ control: "user" }),
      expect.objectContaining({ control: "agent" }),
      expect.objectContaining({ action: "viewport", width: 390, height: 844, mobile: true }),
    ]),
  );
  expect(actions.every((action: any) => Boolean(action.sessionId))).toBe(true);
  await page.screenshot({ path: "../tmp/agent-browser-controls.png" });
});

test("pending browser dialogs stay above the page and use trusted response controls", async ({ page }) => {
  await page.evaluate(() => {
    const w = window as any;
    const sessionId = w.__e2eSubmits[0].sessionId;
    w.__browserActions = [];
    w.paladin.browser.action = async (id: string, args: any) => {
      w.__browserActions.push({ sessionId: id, ...args });
      w.__e2eHub.emit({ event: "browser/dialog", sessionId: id, dialog: null });
    };
    w.__e2eHub.emit({ event: "browser/opened", sessionId, url: "http://localhost:8080" });
    w.__e2eHub.emit({
      event: "browser/dialog",
      sessionId,
      dialog: { type: "prompt", message: "<b>Your name?</b>", defaultValue: "Ada" },
    });
  });
  const dialog = page.locator(".browser-dialog");
  await expect(dialog).toBeVisible();
  await expect(dialog.locator("p")).toHaveText("prompt: <b>Your name?</b>");
  await expect(dialog.locator("b")).toHaveCount(0);
  await dialog.getByRole("textbox", { name: "Dialog response" }).fill("Grace");
  await dialog.getByRole("button", { name: "Accept", exact: true }).click();
  await expect(dialog).toBeHidden();
  expect(await page.evaluate(() => (window as any).__browserActions)).toEqual([
    expect.objectContaining({ action: "dialog", accept: true, text: "Grace" }),
  ]);
});
