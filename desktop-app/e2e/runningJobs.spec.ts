import { test, expect, type Page } from "@playwright/test";

// The Running commands tab lists what the agent left running in this chat,
// stops one on request and keeps the toolbar badge in step with the list.

async function start(page: Page): Promise<string> {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.setViewportSize({ width: 1400, height: 900 });
  await page.goto("/");
  await page.fill("#promptInput", "hello");
  await page.press("#promptInput", "Enter");
  await expect(page.locator("#messages")).toContainText("hello");
  return page.evaluate(
    () => (window as unknown as { __e2eSubmits: { sessionId: string }[] }).__e2eSubmits[0].sessionId,
  );
}

async function openJobs(page: Page): Promise<void> {
  await page.locator("#paneNewChatBtn").click();
  await page
    .locator("#panePicker")
    .getByRole("button", { name: /Running commands/ })
    .click();
  await expect(page.locator("#sidePane .pane-jobs")).toBeVisible();
}

test("the tab says nothing is running when this chat has no commands", async ({ page }) => {
  await start(page);
  await openJobs(page);
  await expect(page.locator("#sidePane .jobs-empty")).toHaveText("Nothing is running.");
});

test("it lists only this chat's commands, and Stop ends one and tells the user", async ({ page }) => {
  const sessionId = await start(page);
  await page.evaluate((id) => {
    (window as unknown as { __e2eRunningJobs: unknown[] }).__e2eRunningJobs = [
      { id: "job-a", sessionId: id, command: "npm run dev", elapsedMs: 65000, auto: true },
      { id: "job-b", sessionId: id, command: "sleep 600", elapsedMs: 5000 },
      { id: "job-c", sessionId: "another-chat", command: "tail -f other.log", elapsedMs: 1000 },
    ];
  }, sessionId);
  await openJobs(page);

  const rows = page.locator("#sidePane .job-row");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0).locator(".job-cmd")).toHaveText("npm run dev");
  await expect(rows.nth(0).locator(".job-meta")).toContainText("auto");
  await expect(rows.nth(1).locator(".job-cmd")).toHaveText("sleep 600");
  await expect(page.locator("#sidePane")).not.toContainText("tail -f other.log");
  await expect(page.locator("#runningJobsCount")).toHaveText("2");
  await expect(page.locator("#runningJobsBtn")).toHaveAttribute("title", "2 commands running");

  await rows.nth(0).getByRole("button", { name: /Stop/ }).click();
  await expect(page.locator("#toast")).toContainText("Stopped the command; the agent will be told.");
  await expect(rows).toHaveCount(1);
  await expect(rows.nth(0).locator(".job-cmd")).toHaveText("sleep 600");
  await expect(page.locator("#runningJobsBtn")).toHaveAttribute("title", "1 command running");
});

test("a failed Stop reports the reason and leaves the command listed", async ({ page }) => {
  const sessionId = await start(page);
  await page.evaluate((id) => {
    const w = window as unknown as {
      __e2eRunningJobs: unknown[];
      __paladinBaseInvoke: (cmd: string, args: unknown) => Promise<unknown>;
    };
    w.__e2eRunningJobs = [{ id: "job-a", sessionId: id, command: "npm run dev", elapsedMs: 1000 }];
    const base = w.__paladinBaseInvoke;
    w.__paladinBaseInvoke = (cmd, args) =>
      cmd === "killJob" ? Promise.reject(new Error("no such job")) : base(cmd, args);
  }, sessionId);
  await openJobs(page);
  await page.locator("#sidePane .job-row").getByRole("button", { name: /Stop/ }).click();
  await expect(page.locator("#toast")).toContainText("Could not stop the command: no such job");
  await expect(page.locator("#sidePane .job-row")).toHaveCount(1);
});
