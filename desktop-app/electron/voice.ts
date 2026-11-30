// Voice dictation: a Moonshine WASM transcriber in a utility process.
//
// The renderer captures microphone audio (getUserMedia) and sends 16 kHz
// mono float32 chunks over IPC. This module forwards them to a utility
// process that owns the WebAssembly module and the streaming transcriber,
// then forwards the line events to the window as `voice:event`. The model
// stays warm for five minutes after a dictation, then the process exits so
// an idle Paladin holds no voice memory at all.
//
// The WebAssembly runtime and the model are the same files on Linux, macOS
// and Windows, so there is nothing native to compile and nothing to ship per
// platform.

import { existsSync, mkdirSync } from "node:fs";
import path from "node:path";
import { app, shell, utilityProcess, type UtilityProcess } from "electron";
import { paladinDataDir } from "./sidecar";
import { discoverVoiceModels } from "./voiceModels";
import { isVoiceEvent } from "./voiceEvents";

import { type VoiceEvent, type VoiceModel, type VoiceOverview } from "../contracts/voice";
export { type VoiceEvent, type VoiceModel, type VoiceOverview };

const MAX_AUDIO_SAMPLES = 16000 * 2; // two seconds; the renderer sends 100 ms
const IDLE_UNLOAD_MS = 5 * 60 * 1000;
const LOAD_TIMEOUT_MS = 30_000;

type ResolvedModel = VoiceModel & { dir: string };

export class VoiceManager {
  private child: UtilityProcess | null = null;
  // A timed-out initialization can still finish; its events belong to no take.
  private timedOutChild: UtilityProcess | null = null;
  private running = false;
  private starting = false;
  private idleTimer: NodeJS.Timeout | null = null;
  private pending: { resolve: () => void; reject: (error: Error) => void; timer: NodeJS.Timeout } | null = null;
  private disposed = false;
  private queue: Promise<unknown> = Promise.resolve();

  onEvent: ((event: VoiceEvent) => void) | null = null;

  private voiceRoot(): string {
    return app.isPackaged ? path.join(process.resourcesPath, "voice") : path.join(__dirname, "..", "voice");
  }

  workerPath(): string {
    return path.join(this.voiceRoot(), "worker.mjs");
  }

  wasmPath(): string {
    return path.join(this.voiceRoot(), "wasm", "dist", "transcriber.js");
  }

  private modelRoots(): string[] {
    return [path.join(this.voiceRoot(), "models"), path.join(paladinDataDir(), "voice", "models")];
  }

  // overview lists the models found in the app bundle and in the user's
  // data directory, and whether the WASM runtime is present at all.
  overview(): VoiceOverview {
    return {
      available: existsSync(this.workerPath()) && existsSync(this.wasmPath()),
      models: this.models(),
      runtime: this.wasmPath(),
    };
  }

  models(): VoiceModel[] {
    return discoverVoiceModels(this.modelRoots());
  }

  private resolve(modelId: string): ResolvedModel | null {
    const model = this.models().find((item) => item.id === modelId);
    if (!model) return null;
    for (const root of this.modelRoots()) {
      const dir = path.join(root, model.id);
      if (existsSync(path.join(dir, "model.json"))) return { ...model, dir };
    }
    return null;
  }

  // start loads the chosen model (or reuses the warm one) and opens a
  // fresh stream. Calls are serialized so a quick second press cannot
  // interleave audio with the first load.
  start(modelId: string): Promise<void> {
    const run = this.queue.then(() => this.startNow(modelId));
    this.queue = run.catch(() => undefined);
    return run;
  }

  private async startNow(modelId: string): Promise<void> {
    if (this.disposed) throw new Error("voice is shutting down");
    const model = this.resolve(modelId);
    if (!model) throw new Error(`voice: model "${modelId}" is not installed`);
    if (!existsSync(this.workerPath()) || !existsSync(this.wasmPath())) {
      throw new Error("voice: the dictation runtime is missing; run `make voice` and restart Paladin");
    }
    this.clearIdle();
    this.starting = true;
    try {
      this.ensureChild();
      // Register the wait before posting: a warm model can answer `ready`
      // in the same tick.
      const ready = this.awaitReady();
      this.post({ type: "load", dir: model.dir, arch: model.arch });
      await ready;
      this.running = true;
    } finally {
      this.starting = false;
    }
  }

  stop(): void {
    if (!this.running) return;
    this.post({ type: "stop" });
  }

  cancel(): void {
    if (!this.running) return;
    this.post({ type: "cancel" });
  }

  // audio accepts one chunk of 16 kHz mono float32 samples. The renderer
  // is the only caller, and main verifies the frame before this point.
  audio(samples: Float32Array): void {
    if (!this.running || samples.length === 0 || samples.length > MAX_AUDIO_SAMPLES) return;
    this.post({ type: "audio", audio: samples });
  }

  openModelsFolder(): string {
    const dir = path.join(paladinDataDir(), "voice", "models");
    mkdirSync(dir, { recursive: true });
    void shell.openPath(dir);
    return dir;
  }

  dispose(): void {
    this.disposed = true;
    this.clearIdle();
    this.rejectPending(new Error("voice is shutting down"));
    this.retireChild();
  }

  private ensureChild(): void {
    if (this.child && this.child === this.timedOutChild) this.retireChild();
    if (this.child) return;
    const child = utilityProcess.fork(this.workerPath(), [], {
      serviceName: "paladin-voice",
      stdio: "pipe",
    });
    this.child = child;
    this.timedOutChild = null;
    child.stdout?.setEncoding("utf8");
    child.stdout?.on("data", (chunk: string) => {
      const text = chunk.trim();
      if (text) console.log(`[voice] ${text}`);
    });
    child.stderr?.setEncoding("utf8");
    child.stderr?.on("data", (chunk: string) => {
      const text = chunk.trim();
      if (text) console.log(`[voice] ${text}`);
    });
    child.on("message", (message: unknown) => {
      // Queued messages can outlive unload/dispose and reach a replacement load.
      if (this.child === child && this.timedOutChild !== child && isVoiceEvent(message)) this.handleEvent(message);
    });
    child.on("exit", (code) => {
      if (this.child !== child) return;
      this.child = null;
      this.timedOutChild = null;
      this.running = false;
      this.rejectPending(new Error("voice: the dictation process exited"));
      if (!this.disposed) {
        console.log(`[voice] process exited (${code})`);
        this.emit({ event: "error", message: "the dictation process stopped unexpectedly" });
      }
    });
  }

  private handleEvent(event: VoiceEvent): void {
    switch (event.event) {
      case "ready":
        this.running = true;
        this.resolvePending();
        break;
      case "stopped":
      case "cancelled":
        this.running = false;
        this.scheduleIdle();
        break;
      case "error":
        this.running = false;
        this.rejectPending(new Error(event.message || "voice: unknown error"));
        // A failed run must not leave the model loaded for good.
        this.scheduleIdle();
        break;
      default:
        break;
    }
    this.emit(event);
  }

  private emit(event: VoiceEvent): void {
    this.onEvent?.(event);
  }

  private awaitReady(): Promise<void> {
    if (this.pending) return Promise.reject(new Error("voice is already loading"));
    return new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending = null;
        this.timedOutChild = this.child;
        this.running = false;
        this.scheduleIdle();
        reject(new Error("voice: the model took too long to load"));
      }, LOAD_TIMEOUT_MS);
      this.pending = { resolve, reject, timer };
    });
  }

  private resolvePending(): void {
    const pending = this.pending;
    if (!pending) return;
    this.pending = null;
    clearTimeout(pending.timer);
    pending.resolve();
  }

  private rejectPending(error: Error): void {
    const pending = this.pending;
    if (!pending) return;
    this.pending = null;
    clearTimeout(pending.timer);
    pending.reject(error);
  }

  private post(message: unknown): void {
    const child = this.child;
    if (!child) return;
    try {
      child.postMessage(message);
    } catch (error) {
      console.log(`[voice] post: ${String(error)}`);
    }
  }

  private scheduleIdle(): void {
    this.clearIdle();
    this.idleTimer = setTimeout(() => {
      this.idleTimer = null;
      this.unloadIdle();
    }, IDLE_UNLOAD_MS);
  }

  private clearIdle(): void {
    if (!this.idleTimer) return;
    clearTimeout(this.idleTimer);
    this.idleTimer = null;
  }

  private unloadIdle(): void {
    // No dictation for five minutes: drop the model and its memory. The
    // next press respawns the process and reloads it.
    if (this.running || this.starting || !this.child) return;
    this.retireChild();
    console.log("[voice] unloaded the idle model");
  }

  private retireChild(): void {
    const child = this.child;
    this.child = null;
    this.timedOutChild = null;
    this.running = false;
    if (!child) return;
    try {
      child.postMessage({ type: "shutdown" });
    } catch {
      // Already gone.
    }
    child.kill();
  }
}
