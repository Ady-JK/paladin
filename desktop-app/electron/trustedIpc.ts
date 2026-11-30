import { type IpcMain, type IpcMainEvent, type IpcMainInvokeEvent, type WebContents } from "electron";
import { isMainWindowFrame } from "./mainWindowPolicy";
import { type DesktopIpcRequests, type DesktopIpcSends } from "../contracts/desktopIpc";

// Handlers live for the app process, but the window can close and reopen.
// Resolve its current contents per call rather than capturing the first frame.
// This checks caller identity only; each handler still validates its own input.
export function createTrustedIpc(ipc: Pick<IpcMain, "handle" | "on">, currentContents: () => WebContents | undefined) {
  function trusted(event: Pick<IpcMainEvent, "sender" | "senderFrame">): boolean {
    const contents = currentContents();
    return isMainWindowFrame(event.sender, event.senderFrame, contents, contents?.mainFrame);
  }

  return {
    handle<C extends keyof DesktopIpcRequests>(
      channel: C,
      handler: (
        event: IpcMainInvokeEvent,
        ...args: Parameters<DesktopIpcRequests[C]>
      ) => Awaited<ReturnType<DesktopIpcRequests[C]>> | Promise<Awaited<ReturnType<DesktopIpcRequests[C]>>>,
    ): void {
      ipc.handle(channel, (event, ...args: unknown[]) => {
        if (!trusted(event)) {
          console.error(`[ipc] refused ${channel} from ${event.senderFrame?.url ?? "unknown frame"}`);
          throw new Error("privileged IPC requires the Paladin main frame");
        }
        return handler(event, ...(args as Parameters<DesktopIpcRequests[C]>));
      });
    },

    // Audio has no request/reply channel. Preserve the silent rejection of
    // foreign frames without producing a log for every incoming audio chunk.
    on<C extends keyof DesktopIpcSends>(
      channel: C,
      handler: (event: IpcMainEvent, ...args: DesktopIpcSends[C]) => void,
    ): void {
      ipc.on(channel, (event, ...args: unknown[]) => {
        if (trusted(event)) handler(event, ...(args as DesktopIpcSends[C]));
      });
    },
  };
}
