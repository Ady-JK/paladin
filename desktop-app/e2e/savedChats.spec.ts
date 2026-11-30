import { test, expect, type Page } from "@playwright/test";

import { addToPane, showPane } from "./modes";

// The pane's history menu lists the chat's saved side chats with a relative
// age, a message count and a delete button, and says why when it cannot.

type W = {
  __e2eSideChats?: unknown[];
  __paladinBaseInvoke: (cmd: string, args: unknown) => Promise<unknown>;
};

async function openMenu(page: Page): Promise<void> {
  await page.fill("#promptInput", "hello");
  await page.press("#promptInput", "Enter");
  await expect(page.locator("#messages")).toContainText("hello");
  await addToPane(page, "chat");
  await page.locator("#paneTabsAdd").click();
}

test.beforeEach(async ({ page }) => {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.goto("/");
  await expect(page.locator("#promptInput")).toBeVisible();
  await showPane(page);
});

test("each saved chat shows its title, relative age and message count", async ({ page }) => {
  await page.evaluate(() => {
    const now = Date.now();
    (window as unknown as W).__e2eSideChats = [
      { id: "a", title: "just now chat", updatedAt: now - 10_000, messageCount: 3 },
      { id: "b", title: "", updatedAt: now - 5 * 60_000, messageCount: 1 },
      { id: "c", title: "older", updatedAt: now - 3 * 3_600_000, messageCount: 2 },
      { id: "d", title: "oldest", updatedAt: now - 2 * 86_400_000, messageCount: 8 },
    ];
  });
  await openMenu(page);
  const menu = page.locator("#paneHistoryMenu");
  await expect(menu.locator(".pane-menu-label")).toHaveText("Saved side chats");
  const items = menu.locator(".pane-hist-item");
  await expect(items).toHaveCount(4);
  await expect(items.nth(0)).toContainText("just now chat");
  await expect(items.nth(0).locator(".pane-hist-meta")).toHaveText("just now · 3 messages");
  await expect(items.nth(1).locator(".truncate")).toHaveText("Side chat");
  await expect(items.nth(1).locator(".pane-hist-meta")).toHaveText("5m ago · 1 messages");
  await expect(items.nth(2).locator(".pane-hist-meta")).toHaveText("3h ago · 2 messages");
  await expect(items.nth(3).locator(".pane-hist-meta")).toHaveText("2d ago · 8 messages");
  await expect(items.nth(1).locator(".pane-hist-del")).toHaveAttribute("aria-label", "Delete side chat");
  await expect(items.nth(0).locator(".pane-hist-del")).toHaveAttribute("aria-label", "Delete just now chat");
});

test("a failed load shows the reason in the menu", async ({ page }) => {
  await page.evaluate(() => {
    const w = window as unknown as W;
    const base = w.__paladinBaseInvoke;
    w.__paladinBaseInvoke = (cmd, args) =>
      cmd === "listSideChats" ? Promise.reject(new Error("history unavailable")) : base(cmd, args);
  });
  await openMenu(page);
  await expect(page.locator("#paneHistoryMenu .side-error")).toHaveText("history unavailable");
});

test("deleting the last saved chat leaves the empty note", async ({ page }) => {
  await page.evaluate(() => {
    (window as unknown as W).__e2eSideChats = [{ id: "only", title: "one", updatedAt: Date.now(), messageCount: 1 }];
  });
  await openMenu(page);
  const menu = page.locator("#paneHistoryMenu");
  await menu.locator(".pane-hist-del").click();
  await expect(menu.locator(".pane-hist-item")).toHaveCount(0);
  await expect(menu).toContainText("No saved side chats.");
});
