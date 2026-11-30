import { _electron as electron, expect, test, type ElectronApplication, type Page } from "@playwright/test";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { type PaladinBridge } from "../contracts/desktopBridge";
import { type Sidecar } from "../electron/sidecar";
import { startNativeCatalog } from "./nativeCatalog";

type BridgeWindow = Window & { paladin: PaladinBridge; require?: unknown; process?: unknown; Buffer?: unknown };
type CoreSwitchTrace = {
  hosts: Sidecar[];
  started: number[];
  stopped: number[];
  restore: () => void;
};
type SwitchGlobal = typeof globalThis & { paladinCoreSwitch?: CoreSwitchTrace };

async function checkResizeSubscriptions(app: ElectronApplication, page: Page): Promise<void> {
  type ResizeWindow = BridgeWindow & {
    resizeCounts: { active: number; retired: number };
    stopActiveResize: () => void;
    stopRetiredResize: () => void;
  };
  await page.evaluate(() => {
    const native = window as unknown as ResizeWindow;
    native.resizeCounts = { active: 0, retired: 0 };
    native.stopActiveResize = native.paladin.windows.onResized(() => native.resizeCounts.active++);
    native.stopRetiredResize = native.paladin.windows.onResized(() => native.resizeCounts.retired++);
  });
  await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].emit("maximize"));
  await expect
    .poll(() => page.evaluate(() => (window as unknown as ResizeWindow).resizeCounts))
    .toEqual({
      active: 1,
      retired: 1,
    });
  await page.evaluate(() => (window as unknown as ResizeWindow).stopRetiredResize());
  await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].emit("unmaximize"));
  // The active subscription observes the same IPC delivery as the removed one.
  // Its second callback is a barrier; no timer is needed to assert detachment.
  await expect
    .poll(() => page.evaluate(() => (window as unknown as ResizeWindow).resizeCounts))
    .toEqual({
      active: 2,
      retired: 1,
    });
  await page.evaluate(() => (window as unknown as ResizeWindow).stopActiveResize());
}

async function checkBridge(page: Page): Promise<void> {
  await expect(page.locator("#promptInput")).toBeVisible();
  const result = await page.evaluate(async () => {
    const native = window as unknown as BridgeWindow;
    return {
      ping: await native.paladin.invoke("ping"),
      globals: [typeof native.require, typeof native.process, typeof native.Buffer],
      tabs: await native.paladin.browser!.action!("session-a", { action: "tabs" }),
    };
  });
  expect(result.ping).toMatchObject({ ok: true });
  expect(result.globals).toEqual(["undefined", "undefined", "undefined"]);
  expect(result.tabs).toEqual({
    tabs: [],
    control: "agent",
  });
  await expect(
    page.evaluate(() =>
      (window as unknown as BridgeWindow).paladin.browser!.action!("session-a", { action: "evaluate" }),
    ),
  ).rejects.toThrow("browser: unsupported user action");
  await expect(
    page.evaluate(() =>
      (window as unknown as BridgeWindow).paladin.browser!.open("bad/session", "https://example.test"),
    ),
  ).rejects.toThrow("browser: invalid arguments");
  await expect(
    page.evaluate(() =>
      (window as unknown as BridgeWindow).paladin.browser!.setBounds({ x: 0, y: 0, width: -1, height: 1 }),
    ),
  ).rejects.toThrow("browser: invalid bounds");
  expect(
    await page.evaluate(() =>
      (window as unknown as BridgeWindow).paladin.views.setBounds({ x: 0, y: 0, width: -1, height: 1 }),
    ),
  ).toBe(false);
  await page.evaluate(() => {
    const frame = document.createElement("iframe");
    frame.id = "ipcIsolationFrame";
    frame.setAttribute("sandbox", "allow-scripts");
    frame.src = new URL("visual-frame.html", document.baseURI).href;
    document.body.append(frame);
  });
  expect(
    await page
      .frameLocator("#ipcIsolationFrame")
      .locator("body")
      .evaluate(() => {
        const native = window as unknown as BridgeWindow;
        return [typeof native.paladin, typeof native.require, typeof native.process, typeof native.Buffer];
      }),
  ).toEqual(["undefined", "undefined", "undefined", "undefined"]);
  await page.locator("#ipcIsolationFrame").evaluate((frame) => frame.remove());
}

async function checkCoreSwitches(app: ElectronApplication, page: Page, profile: string): Promise<void> {
  const userData = await app.evaluate(({ app }) => app.getPath("userData"));
  expect(fs.realpathSync(userData)).toBe(fs.realpathSync(profile));
  await app.evaluate(
    (_electron, modulePath) => {
      const load = process.getBuiltinModule("module").createRequire(modulePath);
      const loaded = load(modulePath) as { Sidecar: { prototype: Sidecar } };
      const prototype = loaded.Sidecar.prototype;
      const start = prototype.start;
      const stop = prototype.stop;
      const pidOf = (host: Sidecar): number | undefined =>
        (host as unknown as { child: { pid?: number } | null }).child?.pid;
      const trace: CoreSwitchTrace = {
        hosts: [],
        started: [],
        stopped: [],
        restore: () => {
          prototype.start = start;
          prototype.stop = stop;
        },
      };
      // Keep only fixture-owned hosts, so a regression cannot orphan a candidate
      // when the normal application shutdown knows only the final active host.
      (globalThis as SwitchGlobal).paladinCoreSwitch = trace;
      prototype.start = function (this: Sidecar): void {
        start.call(this);
        trace.hosts.push(this);
        const pid = pidOf(this);
        if (pid === undefined) throw new Error("fixture candidate did not spawn");
        trace.started.push(pid);
      };
      prototype.stop = function (this: Sidecar, graceMs: number): Promise<void> {
        const pid = pidOf(this);
        return stop.call(this, graceMs).then(() => {
          if (pid !== undefined) trace.stopped.push(pid);
        });
      };
    },
    path.resolve(__dirname, "..", "dist-electron", "sidecar.js"),
  );
  let succeeded = false;
  try {
    const replies = await page.evaluate(async () => {
      const { paladin } = window as unknown as BridgeWindow;
      if (!paladin.core) throw new Error("native core bridge is missing");
      return Promise.all([
        paladin.core.setConnection({ mode: "local" }),
        paladin.core.setConnection({ mode: "local" }),
      ]);
    });
    expect(replies).toEqual([{ mode: "local" }, { mode: "local" }]);
    const result = await app.evaluate(() => {
      const trace = (globalThis as SwitchGlobal).paladinCoreSwitch!;
      return {
        started: trace.started,
        stopped: trace.stopped,
        alive: trace.started.map((pid) => {
          try {
            process.kill(pid, 0);
            return true;
          } catch (error) {
            if ((error as NodeJS.ErrnoException).code === "ESRCH") return false;
            throw error;
          }
        }),
      };
    });
    expect(result.started).toHaveLength(2);
    expect(result.stopped).toContain(result.started[0]);
    expect(result.alive).toEqual([false, true]);
    expect(JSON.parse(fs.readFileSync(path.join(profile, "core-connection.json"), "utf8"))).toEqual({ mode: "local" });
    expect(fs.statSync(path.join(profile, "core-connection.json")).mode & 0o777).toBe(0o600);
    expect(await page.evaluate(() => (window as unknown as BridgeWindow).paladin.invoke("ping"))).toMatchObject({
      ok: true,
    });
    succeeded = true;
  } finally {
    await app.evaluate(async (_electron, keepLast) => {
      const root = globalThis as SwitchGlobal;
      const trace = root.paladinCoreSwitch;
      if (!trace) return;
      trace.restore();
      delete root.paladinCoreSwitch;
      const hosts = trace.hosts.filter((_host, index) => !keepLast || index !== trace.hosts.length - 1);
      const results = await Promise.allSettled(hosts.map((host) => host.stop(1000)));
      for (const result of results) if (result.status === "rejected") throw result.reason;
    }, succeeded);
  }
}

test("native IPC stays isolated and follows a recreated macOS window", async () => {
  test.skip(process.platform !== "darwin", "Other platforms quit when the last app window closes.");
  test.setTimeout(60_000);
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "paladin-main-ipc-"));
  let app: ElectronApplication | undefined;
  let closeCatalog: (() => Promise<void>) | undefined;
  try {
    closeCatalog = await startNativeCatalog(path.join(root, "data"));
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
    const first = await app.firstWindow();
    await checkBridge(first);
    await checkCoreSwitches(app, first, path.join(root, "profile"));
    await checkResizeSubscriptions(app, first);
    await first.close();
    await expect.poll(() => app!.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows().length)).toBe(0);
    const nextWindow = app.waitForEvent("window");
    await app.evaluate(({ app }) => app.emit("activate"));
    const reopened = await nextWindow;
    await checkBridge(reopened);
    await checkResizeSubscriptions(app, reopened);
  } finally {
    try {
      await app?.close();
    } finally {
      try {
        await closeCatalog?.();
      } finally {
        fs.rmSync(root, { recursive: true, force: true });
      }
    }
  }
});
