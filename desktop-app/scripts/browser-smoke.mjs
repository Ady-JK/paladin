// Launch the real Electron smoke in an isolated profile. The live variant
// inherits LITELLM_MASTER_KEY; neither credentials nor general host logs print.
import { spawn } from "node:child_process";
import console from "node:console";
import { mkdtemp, rm } from "node:fs/promises";
import { createRequire } from "node:module";
import os from "node:os";
import path from "node:path";
import process from "node:process";
import { clearTimeout, setTimeout } from "node:timers";
import { fileURLToPath, URL } from "node:url";

const desktop = fileURLToPath(new URL("../", import.meta.url));
const root = await mkdtemp(path.join(os.tmpdir(), "paladin-browser-smoke-"));
const electron = createRequire(import.meta.url)("electron");
const child = spawn(
  electron,
  [".", "--smoke-browser", "--disable-gpu", `--user-data-dir=${path.join(root, "profile")}`],
  {
    cwd: desktop,
    env: {
      ...process.env,
      PALADIN_DATA_DIR: path.join(root, "data"),
      PALADIN_KEYSTORE: "memory",
      PALADIN_SNAPSHOTS: "off",
    },
    detached: process.platform !== "win32",
    stdio: ["ignore", "pipe", "pipe"],
  },
);
let nativePassed = false;
let livePassed = process.env.PALADIN_BROWSER_LIVE_TEST !== "1";
function forward(stream) {
  let pending = "";
  stream.setEncoding("utf8");
  stream.on("data", (data) => {
    pending += data;
    const lines = pending.split("\n");
    pending = lines.pop() ?? "";
    for (const line of lines) {
      if (line.includes("[browser smoke] PASS:")) nativePassed = true;
      if (line.includes("[browser smoke] LIVE PASS:")) livePassed = true;
      if (line.includes("[browser smoke]")) process.stdout.write(line + "\n");
    }
  });
}
forward(child.stdout);
forward(child.stderr);
let timedOut = false;
const stop = () => {
  if (!child.pid) return;
  try {
    if (process.platform === "win32") child.kill("SIGKILL");
    else process.kill(-child.pid, "SIGKILL");
  } catch {
    // The owned test process has already exited.
  }
};
const timer = setTimeout(
  () => {
    timedOut = true;
    stop();
  },
  process.env.PALADIN_BROWSER_LIVE_TEST === "1" ? 240000 : 90000,
);
process.once("SIGINT", stop);
process.once("SIGTERM", stop);
try {
  const code = await new Promise((resolve, reject) => {
    child.once("error", reject);
    child.once("close", resolve);
  });
  if (timedOut) console.error("[browser smoke] FAIL: test exceeded its deadline");
  if (!timedOut && (code !== 0 || !nativePassed || !livePassed))
    console.error(`[browser smoke] FAIL: Electron exited (${code ?? "signal"}) without all required checks passing`);
  process.exitCode = !timedOut && code === 0 && nativePassed && livePassed ? 0 : 1;
} finally {
  clearTimeout(timer);
  process.removeListener("SIGINT", stop);
  process.removeListener("SIGTERM", stop);
  await rm(root, { recursive: true, force: true });
}
