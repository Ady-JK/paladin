// Only the isolated agent browser loads this preload. Expose one bounded,
// synchronous prompt rendezvous; never the app bridge, filesystem or generic IPC.
import { contextBridge, ipcRenderer as electronIpcRenderer } from "electron";
import { type BrowserPromptRenderer, type BrowserPromptReply } from "../contracts/browserPrompt";

const ipcRenderer: BrowserPromptRenderer = electronIpcRenderer;
contextBridge.exposeInMainWorld("__paladinPrompt", (message: unknown, value: unknown): BrowserPromptReply => {
  return ipcRenderer.sendSync(
    "paladin-browser-prompt",
    String(message ?? "").slice(0, 16000),
    String(value ?? "").slice(0, 2000),
  );
});
contextBridge.executeInMainWorld({
  func: () => {
    window.prompt = (message = "", value = "") => {
      const api = window as unknown as { __paladinPrompt(message: string, value: string): string | null };
      return api.__paladinPrompt(message, value);
    };
  },
});
