import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "node:test";
import ts from "typescript";

const root = fileURLToPath(new URL("../", import.meta.url));

test("desktop IPC types check channel direction, arguments and replies across main and preload", () => {
  // TypeScript normalizes compiler-host paths to forward slashes on Windows.
  const file = path.join(root, "electron", "ipc-contract-fixture.ts").replaceAll(path.sep, "/");
  const source = `
    import { type DesktopIpcRenderer, type DesktopEventSender } from "../contracts/desktopIpc";
    import { type BrowserPromptRenderer } from "../contracts/browserPrompt";
    import { createTrustedIpc } from "./trustedIpc";
    import { sendDesktopEvent } from "./desktopEvents";
    declare const renderer: DesktopIpcRenderer;
    declare const guest: BrowserPromptRenderer;
    declare const sender: DesktopEventSender;
    declare const main: ReturnType<typeof createTrustedIpc>;

    const booleanReply: Promise<boolean> = renderer.invoke("views:ensure", "web:a", "https://example.test", "persist:paladin-sites");
    const pending: Promise<string | null> = renderer.invoke("app:takePendingOpen");
    renderer.invoke("agent:invoke", "ping", {});
    renderer.invoke("browser:control", "session-a", "user");
    renderer.send("voice:audio", new Float32Array(2));
    renderer.on("voice:event", (_event, message) => message.event);
    renderer.on("window:resized", () => {});
    main.handle("views:back", (_event, name) => name.length > 0);
    main.handle("voice:stop", () => Promise.resolve(true));
    main.on("voice:audio", (_event, samples) => samples.length);
    const promptReply: string | null = guest.sendSync("paladin-browser-prompt", "Question?", "initial");
    sendDesktopEvent(sender, "agent:event", { event: "turn/done" });
    sendDesktopEvent(sender, "app:open-session", "session-a");
    sendDesktopEvent(sender, "views:state", { name: "web:a", url: "https://example.test", title: "Example", canGoBack: true, canGoForward: false });
    sendDesktopEvent(sender, "voice:event", { event: "line", text: "hello" });
    sendDesktopEvent(sender, "window:resized");
    sendDesktopEvent(null, "window:resized");
    sendDesktopEvent(undefined, "window:resized");
    renderer.on("views:state", (_event, message) => message.canGoBack);

    // @ts-expect-error outgoing pushes cannot use request/reply channels
    sendDesktopEvent(sender, "views:back", "web:a");
    // @ts-expect-error audio travels from preload to main
    sendDesktopEvent(sender, "voice:audio", new Float32Array(2));
    // @ts-expect-error notification targets are session strings
    sendDesktopEvent(sender, "app:open-session", 42);
    // @ts-expect-error resize notifications have no payload
    sendDesktopEvent(sender, "window:resized", {});
    // @ts-expect-error voice payloads use the shared event schema
    sendDesktopEvent(sender, "voice:event", { event: "unknown" });
    // @ts-expect-error personal view state has the full navigation snapshot
    sendDesktopEvent(sender, "views:state", { name: "web:a" });
    // @ts-expect-error personal view state is typed on the receiving side too
    renderer.on("views:state", (_event, message) => message.nonexistent);

    // @ts-expect-error guest prompts cannot invoke desktop capabilities
    guest.invoke("agent:invoke", "ping");
    // @ts-expect-error guest prompts cannot send other channels
    guest.sendSync("agent:invoke", "ping", "");
    // @ts-expect-error the guest preload sends normalized strings
    guest.sendSync("paladin-browser-prompt", 42, "");
    // @ts-expect-error dismissal is a possible reply
    const requiredPromptReply: string = guest.sendSync("paladin-browser-prompt", "Question?", "");

    // @ts-expect-error unregistered request channel
    renderer.invoke("views:delete", "web:a");
    // @ts-expect-error missing required partition
    renderer.invoke("views:ensure", "web:a", "https://example.test");
    // @ts-expect-error a session id is a string
    renderer.invoke("browser:open", 7, "https://example.test");
    // @ts-expect-error browser ownership has two supported values
    renderer.invoke("browser:control", "session-a", "other");
    // @ts-expect-error response type is part of the contract
    const wrongReply: Promise<string> = renderer.invoke("views:back", "web:a");
    // @ts-expect-error renderer-to-main audio is not a request/reply channel
    renderer.invoke("voice:audio", new Float32Array(2));
    // @ts-expect-error audio samples retain their type
    renderer.send("voice:audio", [0, 1]);
    // @ts-expect-error the main frame cannot send a renderer event back as a command
    renderer.send("agent:event", {});
    // @ts-expect-error events have a separate channel set
    renderer.on("voice:start", () => {});
    // @ts-expect-error voice events are typed
    renderer.on("voice:event", (_event, message) => message.nonexistent);
    // @ts-expect-error main handlers must use a registered request channel
    main.handle("views:delete", () => true);
    // @ts-expect-error handler arguments must accept the channel's request
    main.handle("views:back", (_event, name: number) => name > 0);
    // @ts-expect-error main reply must match what preload promises
    main.handle("views:back", () => "wrong");
    // @ts-expect-error promised replies are checked too
    main.handle("voice:stop", () => Promise.resolve("wrong"));
    // @ts-expect-error main listeners receive only renderer-to-main send channels
    main.on("voice:event", () => {});
  `;
  const options = {
    strict: true,
    target: ts.ScriptTarget.ES2020,
    module: ts.ModuleKind.CommonJS,
    moduleResolution: ts.ModuleResolutionKind.Node10,
    skipLibCheck: true,
    noEmit: true,
    types: ["node"],
  };
  const host = ts.createCompilerHost(options);
  host.getCurrentDirectory = () => root;
  const read = host.readFile.bind(host);
  const exists = host.fileExists.bind(host);
  host.readFile = (name) => (name === file ? source : read(name));
  host.fileExists = (name) => name === file || exists(name);
  const program = ts.createProgram([file], options, host);
  const errors = ts.getPreEmitDiagnostics(program);
  assert.equal(
    errors.length,
    0,
    ts.formatDiagnosticsWithColorAndContext(errors, {
      getCanonicalFileName: (name) => name,
      getCurrentDirectory: () => root,
      getNewLine: () => "\n",
    }),
  );
});
