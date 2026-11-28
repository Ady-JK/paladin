// history-scroll.spec.ts covers scrolling back through a long chat: older
// turns load in order above the newest ones, the row the reader is on stays
// where it is while they load, the very first turn can be reached, and Jump to
// start takes the reader there. Rows differ a lot in height on purpose: rows
// that were never on screen count as a 120px placeholder, and trusting that
// guess is what used to throw the reader thousands of pixels away.
import { test, expect, type Page } from "@playwright/test";
import { showSidebar } from "./drawer";

const TURNS = 40;

async function setup(page: Page, turns = TURNS): Promise<void> {
  await page.addInitScript({ path: "e2e/paladin-stub.js" });
  await page.addInitScript((turns) => {
    const w = window as any;
    const base = w.__paladinBaseInvoke;
    const rows: any[] = [];
    let index = 0;
    for (let t = 0; t < turns; t++) {
      rows.push({ role: "user", content: `question ${t}`, createdAt: 1, index: index++ });
      for (let j = 0; j < 9; j++) {
        const lines = j % 3 === 0 ? 1 : j % 3 === 1 ? 6 : 38;
        const body = Array.from({ length: lines }, (_, k) => `line ${k} of ${t}.${j}`).join("\n\n");
        rows.push({ role: "assistant", content: `answer ${t}.${j}\n\n${body}`, createdAt: 1 });
        index++;
      }
    }
    w.__e2eHistory = rows;
    w.__paladinBaseInvoke = async (cmd: string, args: any) => {
      if (cmd === "listSessions")
        return [
          {
            sessionId: "sess-long",
            cwd: "/home/tester/project",
            createdAt: Math.floor(Date.now() / 1000),
            provider: "Opencode Go",
            model: "openai/gpt-4o",
            messageCount: rows.length,
            title: "long",
          },
        ];
      if (cmd === "sessionChanges") return { available: false, turns: [], files: [] };
      return base(cmd, args);
    };
  }, turns);
  await page.goto("/");
  await showSidebar(page);
  await page.click('[data-session="sess-long"]');
  await expect(page.locator("#sessionLabel")).toHaveText("sess-lon");
  await expect(page.locator("#messages .bubble-user").last()).toHaveText(`question ${turns - 1}`);
}

const questions = (page: Page) =>
  page.evaluate(() =>
    Array.from(document.querySelectorAll("#messages .bubble-user")).map((el) =>
      Number((el.textContent || "").replace("question ", "")),
    ),
  );

const scrollTop = (page: Page) => page.evaluate(() => (document.querySelector("#chatView") as HTMLElement).scrollTop);

// scrollUp is a reader starting to go back through the chat: a few wheel ticks
// up from the newest row. Jump to start only offers itself once they have.
async function scrollUp(page: Page): Promise<void> {
  await hoverChat(page);
  await page.mouse.wheel(0, -400);
  await expect(page.locator("#jumpLatestBtn")).toBeVisible();
}

async function hoverChat(page: Page): Promise<void> {
  const box = (await page.locator("#chatView").boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
}

// wheelToTop scrolls up with real wheel input until the first turn is on
// screen or the guard runs out.
async function wheelUpUntil(page: Page, done: () => Promise<boolean>): Promise<void> {
  await hoverChat(page);
  for (let i = 0; i < 400 && !(await done()); i++) {
    await page.mouse.wheel(0, -500);
    await page.waitForTimeout(20);
  }
}

test("scrolling up loads older turns in order, ending with the first one at the top", async ({ page }) => {
  await setup(page);
  await wheelUpUntil(
    page,
    async () => (await scrollTop(page)) <= 0 && (await page.locator(".history-earlier").count()) === 0,
  );
  await page.waitForTimeout(300);
  // Every turn exactly once, oldest first, newest last. Older turns used to
  // pile up in reverse and the oldest ones landed below the newest message.
  expect(await questions(page)).toEqual(Array.from({ length: TURNS }, (_, i) => i));
  await expect(page.locator(".history-earlier")).toHaveCount(0);
  await expect(page.locator("#messages .bubble-user").first()).toBeInViewport();
  expect(await scrollTop(page)).toBe(0);
});

test("the row you are reading stays put while an older turn loads", async ({ page }) => {
  await setup(page);
  // Watch the row at the top of the view: sampled on every scroll event (so
  // before any load acts on it) and compared right after, and again once the
  // layout has had time to settle, with no input in between.
  await page.evaluate(() => {
    const view = document.querySelector("#chatView") as HTMLElement;
    const messages = document.querySelector("#messages") as HTMLElement;
    const w = window as any;
    w.__prepend = null;
    let last: { row: HTMLElement; offset: number; height: number } | null = null;
    const offsetOf = (row: HTMLElement) =>
      Math.round(row.getBoundingClientRect().top - view.getBoundingClientRect().top);
    view.addEventListener(
      "scroll",
      () => {
        const top = view.getBoundingClientRect().top;
        const rows = Array.from(messages.querySelectorAll<HTMLElement>(".turn-row"));
        const row = rows.find((r) => r.getBoundingClientRect().bottom > top + 1);
        if (row) last = { row, offset: offsetOf(row), height: view.scrollHeight };
      },
      true,
    );
    new MutationObserver((list) => {
      if (w.__prepend || !last) return;
      const added = list.some((m) =>
        Array.from(m.addedNodes).some((n) => (n as HTMLElement).classList?.contains("turn-row")),
      );
      if (!added) return;
      const seen = last;
      const result: any = { before: seen.offset, right: offsetOf(seen.row), grew: view.scrollHeight - seen.height };
      w.__prepend = result;
      setTimeout(() => (result.settled = offsetOf(seen.row)), 900);
    }).observe(messages, { childList: true });
  });
  await hoverChat(page);
  for (let i = 0; i < 600 && !(await page.evaluate(() => (window as any).__prepend)); i++) {
    await page.mouse.wheel(0, -120);
    await page.waitForTimeout(16);
  }
  await page.waitForTimeout(1300);
  const result = await page.evaluate(() => (window as any).__prepend);
  expect(result, "scrolling up should have loaded an older turn").not.toBeNull();
  expect(result.grew).toBeGreaterThan(500);
  // Right after the insert, and after the layout settles, the row is where it was.
  expect(Math.abs(result.right - result.before)).toBeLessThanOrEqual(2);
  expect(Math.abs(result.settled - result.before)).toBeLessThanOrEqual(2);
});

test("Jump to start loads every older turn and lands on the first message", async ({ page }) => {
  await setup(page);
  const jump = page.locator("#jumpStartBtn");
  // Most of the chat is not painted yet, so there is a start to jump to, but
  // not while the reader is at the newest message.
  await expect(jump).toBeHidden();
  await scrollUp(page);
  await expect(jump).toBeVisible();
  await expect(jump).toContainText("Jump to start");
  await jump.click();
  await expect(page.locator("#messages .bubble-user").first()).toHaveText("question 0");
  await expect(page.locator("#messages .bubble-user").first()).toBeInViewport();
  expect(await questions(page)).toEqual(Array.from({ length: TURNS }, (_, i) => i));
  expect(await scrollTop(page)).toBe(0);
  await expect(page.locator(".history-earlier")).toHaveCount(0);
  // Nothing above any more, so the button goes away; the newest row is far
  // below, so Jump to latest takes over.
  await expect(jump).toBeHidden();
  await expect(page.locator("#jumpLatestBtn")).toBeVisible();
  await page.locator("#jumpLatestBtn").click();
  await expect
    .poll(() =>
      page.evaluate(() => {
        const view = document.querySelector("#chatView") as HTMLElement;
        return view.scrollHeight - view.scrollTop - view.clientHeight;
      }),
    )
    .toBeLessThanOrEqual(2);
});

test("Jump to start shows it is working and is not clickable twice", async ({ page }) => {
  await setup(page);
  await page.evaluate(() => {
    const w = window as any;
    const base = w.__paladinBaseInvoke;
    w.__paladinBaseInvoke = async (cmd: string, args: any) => {
      if (cmd === "sessionHistoryPage") await new Promise((resolve) => setTimeout(resolve, 150));
      return base(cmd, args);
    };
  });
  const jump = page.locator("#jumpStartBtn");
  await scrollUp(page);
  await jump.click();
  await expect(jump).toHaveClass(/is-busy/);
  await expect(jump).toBeDisabled();
  await expect(jump).toContainText("Loading history");
  await expect(page.locator("#messages .bubble-user").first()).toHaveText("question 0");
  await expect(jump).toBeHidden();
});

test("a short chat offers no Jump to start", async ({ page }) => {
  await setup(page, 3);
  await expect(page.locator("#jumpStartBtn")).toBeHidden();
  await expect(page.locator(".history-earlier")).toHaveCount(0);
});

test("a blank new chat has no Jump to start left over from the last one", async ({ page }) => {
  await setup(page);
  await scrollUp(page);
  await expect(page.locator("#jumpStartBtn")).toBeVisible();
  await page.click("#newSessionBtn");
  await page.locator("#sessionStartBtn").click();
  await expect(page.locator("#sessionLabel")).toHaveText("—");
  await expect(page.locator("#jumpStartBtn")).toBeHidden();
});

test("Jump to start sits at the top left of the chat, not above the composer", async ({ page }) => {
  await setup(page);
  await scrollUp(page);
  const jump = page.locator("#jumpStartBtn");
  await expect(jump).toBeVisible();
  // It lives with the conversation, not in the composer's float layer.
  await expect(page.locator("footer #jumpStartBtn")).toHaveCount(0);
  const box = (await jump.boundingBox())!;
  const view = (await page.locator("#chatView").boundingBox())!;
  const composer = (await page.locator(".composer-float").boundingBox())!;
  expect(box.y).toBeGreaterThanOrEqual(view.y);
  expect(box.y - view.y).toBeLessThan(40);
  expect(box.x - view.x).toBeLessThan(40);
  expect(box.y + box.height).toBeLessThan(composer.y);
  // Jump to latest stays down by the composer.
  const latest = (await page.locator("#jumpLatestBtn").boundingBox())!;
  expect(latest.y).toBeGreaterThan(box.y + 200);
});

test("Jump to start appears when the reader scrolls up and goes when they are back at the bottom", async ({ page }) => {
  await setup(page);
  const jump = page.locator("#jumpStartBtn");
  await expect(jump).toBeHidden();
  await scrollUp(page);
  await expect(jump).toBeVisible();
  await page.locator("#jumpLatestBtn").click();
  await expect(jump).toBeHidden();
  await expect(page.locator("#jumpLatestBtn")).toBeHidden();
});
