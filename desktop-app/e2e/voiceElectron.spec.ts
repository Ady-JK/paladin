import { _electron as electron, expect, test, type ElectronApplication } from "@playwright/test";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { type PaladinBridge } from "../contracts/desktopBridge";
import { type VoiceEvent } from "../contracts/voice";
import { startNativeCatalog } from "./nativeCatalog";

type VoiceWindow = Window & {
  paladin: PaladinBridge;
  voiceEvents: VoiceEvent[];
  stopVoiceEvents: () => void;
};

async function workerPids(app: ElectronApplication): Promise<number[]> {
  return app.evaluate(({ app }) =>
    app
      .getAppMetrics()
      .filter((metric) => metric.name === "paladin-voice")
      .map((metric) => metric.pid),
  );
}

test("native voice streams through preload and reuses its warm worker", async () => {
  test.setTimeout(60_000);
  const desktop = path.resolve(__dirname, "..");
  test.skip(
    !fs.existsSync(path.join(desktop, "voice", "wasm", "dist", "transcriber.js")) ||
      !fs.existsSync(path.join(desktop, "voice", "worker.mjs")),
    "make voice prepares the vendored runtime and worker for this native test",
  );
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "paladin-voice-"));
  let app: ElectronApplication | undefined;
  let closeCatalog: (() => Promise<void>) | undefined;
  try {
    closeCatalog = await startNativeCatalog(path.join(root, "data"));
    app = await electron.launch({
      args: [".", `--user-data-dir=${path.join(root, "profile")}`, "--disable-gpu"],
      cwd: desktop,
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
    const page = await app.firstWindow();
    await expect(page.locator("#promptInput")).toBeVisible();
    await expect(page.locator("#modelSelectLabel")).toHaveText("native-fixture");
    const overview = await page.evaluate(async () => {
      const native = window as unknown as VoiceWindow;
      native.voiceEvents = [];
      native.stopVoiceEvents = native.paladin.voice!.onEvent((event) => native.voiceEvents.push(event));
      return native.paladin.voice!.overview();
    });
    expect(overview.available).toBe(true);
    expect(overview.models.some((model) => model.id === "tiny-streaming-en")).toBe(true);
    await page.evaluate(() => (window as unknown as VoiceWindow).paladin.voice!.start("tiny-streaming-en"));
    await expect
      .poll(() =>
        page.evaluate(() => (window as unknown as VoiceWindow).voiceEvents.filter((e) => e.event === "ready").length),
      )
      .toBe(1);
    const pids = await workerPids(app);
    expect(pids).toHaveLength(1);

    // Synthetic silence exercises the real float32 IPC and WASM stream without
    // asking for a microphone or recording ambient audio.
    await page.evaluate(async () => {
      const voice = (window as unknown as VoiceWindow).paladin.voice!;
      voice.audio(new Float32Array(1600));
      await voice.stop();
    });
    await expect
      .poll(() =>
        page.evaluate(() => (window as unknown as VoiceWindow).voiceEvents.some((e) => e.event === "stopped")),
      )
      .toBe(true);

    await page.evaluate(() => (window as unknown as VoiceWindow).paladin.voice!.start("tiny-streaming-en"));
    await expect
      .poll(() =>
        page.evaluate(() => (window as unknown as VoiceWindow).voiceEvents.filter((e) => e.event === "ready").length),
      )
      .toBe(2);
    expect(await workerPids(app)).toEqual(pids);
    await page.evaluate(async () => {
      const native = window as unknown as VoiceWindow;
      native.paladin.voice!.audio(new Float32Array(1600));
      await native.paladin.voice!.cancel();
    });
    await expect
      .poll(() =>
        page.evaluate(() => (window as unknown as VoiceWindow).voiceEvents.some((e) => e.event === "cancelled")),
      )
      .toBe(true);
    expect(
      await page.evaluate(() => (window as unknown as VoiceWindow).voiceEvents.filter((e) => e.event === "error")),
    ).toEqual([]);
    await page.evaluate(() => (window as unknown as VoiceWindow).stopVoiceEvents());
    await app.close();
    app = undefined;
    await expect
      .poll(() => {
        try {
          process.kill(pids[0], 0);
          return true;
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code === "ESRCH") return false;
          throw error;
        }
      })
      .toBe(false);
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
