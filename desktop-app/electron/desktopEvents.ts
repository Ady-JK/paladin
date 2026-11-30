import { type DesktopEventSender, type DesktopIpcEvents } from "../contracts/desktopIpc";

// Callers retain window selection and error handling: reload failures are
// tolerated on some delivery paths and propagated on others.
export function sendDesktopEvent<C extends keyof DesktopIpcEvents>(
  contents: DesktopEventSender | null | undefined,
  channel: C,
  ...args: DesktopIpcEvents[C]
): void {
  contents?.send(channel, ...args);
}
