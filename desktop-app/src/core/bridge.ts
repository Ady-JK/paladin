// bridge.ts probes for the native bridge.
// Under Electron the preload exposes window.paladin; in e2e runs the
// Playwright stub injects the same shape.

import { type PaladinBridge } from "../../contracts/desktopBridge";
export { type PaladinBridge };
export { type VoiceEvent, type VoiceModel } from "../../contracts/voice";

declare global {
  interface Window {
    paladin?: PaladinBridge;
  }
}

export function hasBridge(): boolean {
  return window.paladin !== undefined;
}

export function bridge(): PaladinBridge {
  if (!window.paladin) {
    throw new Error("native bridge is missing (run under Electron)");
  }
  return window.paladin;
}
