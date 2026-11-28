import { expect, test } from "@playwright/test";
import { showSidebar } from "./drawer";

test("status changes update the affected rows without replacing the sidebar or focused controls", async ({ page }) => {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.addInitScript(() => {
    (window as any).__e2eExtraSessions = [
      { sessionId: "activity-a", cwd: "/home/tester/project", title: "Background work", messageCount: 0 },
      { sessionId: "activity-b", cwd: "/home/tester/project", title: "Unrelated work", messageCount: 0 },
    ];
  });
  await page.goto("/");
  await showSidebar(page);
  const unrelated = page.locator('#sessionList [data-session="activity-b"]');
  await unrelated.focus();
  await page.evaluate(() => {
    const w = window as any;
    w.__unrelated = document.querySelector('[data-session="activity-b"]');
    w.__affected = document.querySelector('[data-session="activity-a"]')!.parentElement;
    w.__e2eHub.emit({
      event: "turn/start",
      sessionId: "activity-a",
      turnId: "activity-turn",
      turn: { sessionId: "activity-a", turnId: "activity-turn", message: "work", state: "running" },
    });
  });
  await expect(page.locator('.session-row:has([data-session="activity-a"])')).toHaveAttribute("data-live", "running");
  expect(
    await page.evaluate(() => (window as any).__unrelated === document.querySelector('[data-session="activity-b"]')),
  ).toBe(true);
  expect(
    await page.evaluate(
      () => (window as any).__affected === document.querySelector('[data-session="activity-a"]')!.parentElement,
    ),
  ).toBe(true);
  await expect(unrelated).toBeFocused();
  await page.evaluate(() => {
    const w = window as any;
    w.__e2eHub.emit({
      event: "chat/approval",
      sessionId: "activity-a",
      turnId: "activity-turn",
      approval: {
        id: "a1",
        tool: "shell",
        kind: "shell",
        command: "echo test",
        reasons: [],
        choices: ["once", "deny"],
        state: "pending",
      },
    });
  });
  await expect(page.locator('.session-row:has([data-session="activity-a"])')).toHaveAttribute("data-live", "approval");
  await expect(unrelated).toBeFocused();
  expect(
    await page.evaluate(
      () => (window as any).__affected === document.querySelector('[data-session="activity-a"]')!.parentElement,
    ),
  ).toBe(true);
});
