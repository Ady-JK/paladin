// sidebar-engines.spec.ts covers how the sessions drawer tells engines apart: a
// project is one flat list (no sections per engine), and every row, in a
// project and in Recents, wears a chip saying Paladin, Codex or Claude, each in
// its own colour: purple, gray and orange.
import { test, expect, type Page } from "@playwright/test";
import { showSidebar } from "./drawer";

const now = Math.floor(Date.now() / 1000);
const SESSIONS = [
  { sessionId: "p-codex", cwd: "/work/mixed", title: "codex one", at: now, harness: "codex" },
  { sessionId: "p-claude", cwd: "/work/mixed", title: "claude one", at: now - 10, harness: "claude" },
  { sessionId: "p-paladin", cwd: "/work/mixed", title: "paladin one", at: now - 20 },
  { sessionId: "p-codex-2", cwd: "/work/mixed", title: "codex two", at: now - 30, harness: "codex" },
  { sessionId: "solo", cwd: "/work/solo", title: "only paladin", at: now - 40 },
];

async function setup(page: Page): Promise<void> {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.addInitScript((sessions) => {
    const w = window as any;
    const base = w.__paladinBaseInvoke;
    w.__paladinBaseInvoke = async (cmd: string, args: any) => {
      if (cmd === "listSessions") {
        return sessions.map((s: any) => ({
          sessionId: s.sessionId,
          cwd: s.cwd,
          createdAt: s.at,
          provider: "Opencode Go",
          model: "openai/gpt-4o",
          messageCount: 2,
          title: s.title,
          ...(s.harness ? { harness: s.harness } : {}),
        }));
      }
      return base(cmd, args);
    };
  }, SESSIONS);
  await page.goto("/");
  await showSidebar(page);
  await expect(page.locator('[data-session="p-codex"]')).toBeVisible();
}

test("a project is one flat list in recency order, with no engine sections", async ({ page }) => {
  await setup(page);
  const project = page.locator('.project[data-cwd="/work/mixed"]');
  await expect(project.locator(".project-engine, .project-engine-label")).toHaveCount(0);
  await expect(project.locator("[data-session]")).toHaveText(["codex one", "claude one", "paladin one", "codex two"]);
  await expect(page.locator('.project[data-cwd="/work/solo"] .project-engine-label')).toHaveCount(0);
});

test("every row names its engine in a visible chip: Paladin, Codex or Claude", async ({ page }) => {
  await setup(page);
  const project = page.locator('.project[data-cwd="/work/mixed"]');
  const chip = (id: string) => project.locator(`.session-row:has([data-session="${id}"]) .session-harness`);
  await expect(chip("p-paladin")).toHaveText("Paladin");
  await expect(chip("p-codex")).toHaveText("Codex");
  await expect(chip("p-claude")).toHaveText("Claude");
  await expect(chip("p-claude")).toBeVisible();
  // Recents says the same.
  const recent = (title: string) =>
    page.locator("#recentList .recent-row", { hasText: title }).locator(".session-harness");
  await expect(recent("claude one")).toHaveText("Claude");
  await expect(recent("codex one")).toHaveText("Codex");
  await expect(recent("paladin one")).toHaveText("Paladin");
});

// hue reads a computed "rgb(r, g, b)" and says which of the three families it is.
function hue(color: string): "purple" | "gray" | "orange" | "other" {
  const [r, g, b] = (color.match(/[\d.]+/g) ?? []).slice(0, 3).map(Number);
  if (Math.max(r, g, b) - Math.min(r, g, b) < 28) return "gray";
  if (b > r && r > g) return "purple";
  if (r > g && g > b && r - b > 70) return "orange";
  return "other";
}

for (const theme of ["light", "dark"] as const) {
  test(`Paladin is purple, Codex gray and Claude orange (${theme})`, async ({ page }) => {
    await setup(page);
    await page.evaluate((t) => document.documentElement.classList.toggle("dark", t === "dark"), theme);
    const colour = (id: string) =>
      page
        .locator(`#recentList .recent-row:has([data-recent="${id}"]) .session-harness`)
        .evaluate((el) => getComputedStyle(el).color);
    expect(hue(await colour("p-paladin"))).toBe("purple");
    expect(hue(await colour("p-codex"))).toBe("gray");
    expect(hue(await colour("p-claude"))).toBe("orange");
  });
}

test("search keeps the flat list and folding hides it with the project", async ({ page }) => {
  await setup(page);
  await page.fill("#searchInput", "codex");
  const project = page.locator('.project[data-cwd="/work/mixed"]');
  await expect(project.locator("[data-session]")).toHaveText(["codex one", "codex two"]);
  await page.fill("#searchInput", "");
  await project.locator(".project-head").click();
  await expect(project.locator("[data-session]").first()).toBeHidden();
  await project.locator(".project-head").click();
  await expect(project.locator("[data-session]").first()).toBeVisible();
});
