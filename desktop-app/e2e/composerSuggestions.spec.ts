import { test, expect } from "@playwright/test";
import { showSidebar } from "./drawer";

const menus = [
  { name: "file mentions", prefix: "@src/", popup: "mentionPopup", rows: 3, first: "@main.go", last: "@app.go" },
  {
    name: "Paladin skills",
    prefix: "/skill ",
    popup: "skillPopup",
    rows: 4,
    first: "/skill reviewer ",
    last: "/skill lint ",
  },
  { name: "Codex skills", prefix: "$", popup: "skillPopup", rows: 2, first: "$guava ", last: "$documents:documents " },
];

for (const menu of menus) {
  test(`${menu.name} wrap keyboard selection and accept without sending`, async ({ page }) => {
    await page.addInitScript({ path: "e2e/paladin-stub.js" });
    await page.goto("/");
    await expect(page.locator("#promptInput")).toBeVisible();
    if (menu.name === "Codex skills") {
      await showSidebar(page);
      await page.click("#newSessionBtn");
      await page.click("#sessionStartCodexBtn");
      await expect(page.locator("body")).toHaveClass(/harness-codex/);
    }
    const popup = page.locator(`#${menu.popup}`);
    await page.fill("#promptInput", menu.prefix);
    await expect(popup.locator("[data-idx]")).toHaveCount(menu.rows);
    await expect(popup).toBeVisible();
    await page.keyboard.press("ArrowUp");
    await page.keyboard.press("Tab");
    await expect(page.locator("#promptInput")).toHaveValue(menu.last);
    await expect(popup).toBeHidden();
    await expect(page.locator("#promptInput")).toBeFocused();

    await page.fill("#promptInput", menu.prefix);
    await expect(popup).toBeVisible();
    await expect(popup.locator("[data-idx]")).toHaveCount(menu.rows);
    for (let i = 0; i < menu.rows; i++) await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    await expect(page.locator("#promptInput")).toHaveValue(menu.first);
    await expect(popup).toBeHidden();
    expect(await page.evaluate(() => (window as any).__e2eSubmits ?? [])).toHaveLength(0);

    await page.fill("#promptInput", menu.prefix);
    await expect(popup).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(popup).toBeHidden();
    await expect(page.locator("#promptInput")).toHaveValue(menu.prefix);
  });
}
