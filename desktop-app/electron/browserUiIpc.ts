import { type BrowserManager } from "./browser";
import { type createTrustedIpc } from "./trustedIpc";
import { validSessionId } from "./guestPolicy";
import { browserUserAction, isViewBounds, requireSessionId } from "./browserIpc";

interface BrowserIpcOptions {
  handle: ReturnType<typeof createTrustedIpc>["handle"];
  browsers: Pick<
    BrowserManager,
    | "execute"
    | "setPrivateNetwork"
    | "setControl"
    | "show"
    | "setBounds"
    | "drop"
    | "pick"
    | "cancelPick"
    | "getNotes"
    | "clearNotes"
  >;
  toolsList: () => Promise<unknown>;
  isLocal: () => boolean;
}

// Register once per app process: IDs outlive macOS window recreation.
// Host lookups and connection mode stay live through the supplied callbacks.
export function registerBrowserIpc({ handle, browsers, toolsList, isLocal }: BrowserIpcOptions): void {
  let nextUIBrowserID = 0;

  handle("browser:open", async (_e, sessionId: unknown, url: unknown) => {
    if (!validSessionId(sessionId) || typeof url !== "string") throw new Error("browser: invalid arguments");
    // A URL typed in the pane follows the same private-network switch
    // as the agent's requests; without an answer the last one stands.
    const tools = (await toolsList().catch(() => null)) as {
      behavior?: { webPrivateNetwork?: boolean };
    } | null;
    if (tools?.behavior && isLocal()) {
      browsers.setPrivateNetwork(tools.behavior.webPrivateNetwork === true);
    }
    const reply = await browsers.execute({
      event: "browser/request",
      id: `ui-${++nextUIBrowserID}`,
      sessionId,
      action: "open",
      fromUser: true,
      url,
    });
    if (!reply.ok) throw new Error(reply.error ?? "browser open failed");
    return reply.result;
  });
  handle("browser:action", async (_e, sessionId: unknown, raw: unknown) => {
    const req = browserUserAction(sessionId, raw, () => `ui-${++nextUIBrowserID}`);
    const reply = await browsers.execute(req);
    if (!reply.ok) throw new Error(reply.error ?? "browser action failed");
    return reply.result;
  });
  handle("browser:control", (_e, sessionId: unknown, control: unknown) => {
    if (control !== "agent" && control !== "user") throw new Error("invalid browser owner");
    return browsers.setControl(requireSessionId(sessionId), control);
  });
  handle("browser:show", (_e, sessionId: unknown) => {
    if (sessionId !== null && !validSessionId(sessionId)) throw new Error("browser: invalid session");
    return browsers.show(sessionId);
  });
  handle("browser:setBounds", (_e, bounds: unknown) => {
    if (!isViewBounds(bounds)) throw new Error("browser: invalid bounds");
    return browsers.setBounds(bounds);
  });
  handle("browser:drop", (_e, sessionId: unknown) => {
    browsers.drop(requireSessionId(sessionId));
    return true;
  });
  handle("browser:pick", (_e, sessionId: unknown) => browsers.pick(requireSessionId(sessionId)));
  handle("browser:cancelPick", (_e, sessionId: unknown) => browsers.cancelPick(requireSessionId(sessionId)));
  handle("browser:getNotes", (_e, sessionId: unknown) => browsers.getNotes(requireSessionId(sessionId)));
  handle("browser:clearNotes", (_e, sessionId: unknown) => browsers.clearNotes(requireSessionId(sessionId)));
}
