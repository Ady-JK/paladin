// Preload: the only bridge between renderer and Electron main.
// Renderer gets window.paladin; nothing else leaks (sandbox + isolation on).

import { contextBridge, ipcRenderer as electronIpcRenderer } from "electron";
import { type PaladinBridge } from "../contracts/desktopBridge";
import { type DesktopIpcRenderer, type DesktopIpcRequests } from "../contracts/desktopIpc";
import { type VoiceEvent } from "../contracts/voice";

const ipcRenderer: DesktopIpcRenderer = electronIpcRenderer;
type ConnectionInput = Parameters<DesktopIpcRequests["core:setConnection"]>[0];

const listeners = new Set<(msg: unknown) => void>();
let armed = false;

// arm installs the single agent:event listener on first subscribe and
// fans every turn event out to the onEvent subscribers.
// It belongs to the window's preload lifetime. Unsubscribing removes the
// callback; later subscribers reuse the same transport listener.
function arm(): void {
  if (armed) return;
  armed = true;
  ipcRenderer.on("agent:event", (_e, msg: unknown) => {
    for (const cb of listeners) {
      try {
        cb(msg);
      } catch (err) {
        console.error("agent event listener failed", err);
      }
    }
  });
}

if (process.isMainFrame)
  contextBridge.exposeInMainWorld("paladin", {
    invoke: (method: string, params: unknown = {}) => ipcRenderer.invoke("agent:invoke", method, params),
    core: {
      connection: () => ipcRenderer.invoke("core:connection"),
      setConnection: (value: ConnectionInput) => ipcRenderer.invoke("core:setConnection", value),
    },

    // onEvent subscribes to every turn event (chat/*, turn/*) for every
    // session; returns an unsubscribe.
    onEvent: (cb: (msg: unknown) => void): (() => void) => {
      arm();
      listeners.add(cb);
      return () => listeners.delete(cb);
    },

    // onOpenSession fires when a native notification is clicked.
    onOpenSession: (cb: (sessionId: string) => void): (() => void) => {
      const fn = (_e: unknown, id: string): void => cb(id);
      ipcRenderer.on("app:open-session", fn);
      return () => ipcRenderer.removeListener("app:open-session", fn);
    },

    takePendingOpen: (): Promise<string | null> => ipcRenderer.invoke("app:takePendingOpen"),
    metrics: () => ipcRenderer.invoke("app:metrics"),

    views: {
      ensure: (name: string, url: string, partition: string) =>
        ipcRenderer.invoke("views:ensure", name, url, partition),
      show: (name: string) => ipcRenderer.invoke("views:show", name),
      setBounds: (bounds: { x: number; y: number; width: number; height: number }) =>
        ipcRenderer.invoke("views:setBounds", bounds),
      snapshot: (): Promise<string | null> => ipcRenderer.invoke("views:snapshot"),
      navigate: (name: string, url: string) => ipcRenderer.invoke("views:navigate", name, url),
      reload: (name: string) => ipcRenderer.invoke("views:reload", name),
      back: (name: string) => ipcRenderer.invoke("views:back", name),
      forward: (name: string) => ipcRenderer.invoke("views:forward", name),
      drop: (name: string) => ipcRenderer.invoke("views:drop", name),
      setTheme: (theme: "dark" | "light") => ipcRenderer.invoke("views:setTheme", theme),
      onState: (cb: (state: unknown) => void): (() => void) => {
        const fn = (_e: unknown, state: unknown): void => cb(state);
        ipcRenderer.on("views:state", fn);
        return () => ipcRenderer.removeListener("views:state", fn);
      },
    },

    browser: {
      action: (sessionId: string, request: Record<string, unknown>) =>
        ipcRenderer.invoke("browser:action", sessionId, request),
      control: (sessionId: string, control: "agent" | "user") =>
        ipcRenderer.invoke("browser:control", sessionId, control),
      open: (sessionId: string, url: string) => ipcRenderer.invoke("browser:open", sessionId, url),
      show: (sessionId: string | null) => ipcRenderer.invoke("browser:show", sessionId),
      setBounds: (bounds: { x: number; y: number; width: number; height: number }) =>
        ipcRenderer.invoke("browser:setBounds", bounds),
      drop: (sessionId: string) => ipcRenderer.invoke("browser:drop", sessionId),
      pick: (sessionId: string) => ipcRenderer.invoke("browser:pick", sessionId),
      cancelPick: (sessionId: string) => ipcRenderer.invoke("browser:cancelPick", sessionId),
      getNotes: (sessionId: string) => ipcRenderer.invoke("browser:getNotes", sessionId),
      clearNotes: (sessionId: string) => ipcRenderer.invoke("browser:clearNotes", sessionId),
    },

    voice: {
      overview: () => ipcRenderer.invoke("voice:overview"),
      start: (modelId: string) => ipcRenderer.invoke("voice:start", modelId),
      // Fire-and-forget: one call per ~100 ms of audio.
      audio: (samples: Float32Array) => ipcRenderer.send("voice:audio", samples),
      stop: () => ipcRenderer.invoke("voice:stop"),
      cancel: () => ipcRenderer.invoke("voice:cancel"),
      openFolder: () => ipcRenderer.invoke("voice:openFolder"),
      onEvent: (cb: (msg: VoiceEvent) => void): (() => void) => {
        const fn = (_e: unknown, msg: VoiceEvent): void => cb(msg);
        ipcRenderer.on("voice:event", fn);
        return () => ipcRenderer.removeListener("voice:event", fn);
      },
    },

    shell: {
      openExternal: (url: string) => ipcRenderer.invoke("shell:openExternal", url),
    },

    dialog: {
      pickDirectory: (defaultPath: string | null) => ipcRenderer.invoke("dialog:pickDirectory", defaultPath),
    },

    windows: {
      minimize: () => ipcRenderer.invoke("window:minimize"),
      toggleMaximize: () => ipcRenderer.invoke("window:toggleMaximize"),
      close: () => ipcRenderer.invoke("window:close"),
      isMaximized: () => ipcRenderer.invoke("window:isMaximized"),
      onResized: (cb: () => void) => {
        const fn = (): void => cb();
        ipcRenderer.on("window:resized", fn);
        return () => ipcRenderer.removeListener("window:resized", fn);
      },
    },
  } satisfies PaladinBridge);
