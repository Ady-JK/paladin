// Real Electron + Playwright smoke, using only an ephemeral loopback server
// (web-site names are mapped to it, see main.ts).
import { createServer } from "node:http";
import { existsSync } from "node:fs";
import path from "node:path";
import type { AddressInfo } from "node:net";
import { app, BrowserWindow, session } from "electron";
import type { Page } from "@playwright/test";
import { browserLiveCheck } from "./browserLive";
import { BrowserManager, type BrowserReply, type BrowserRequest, type EgressSetup } from "./browser";

// FlakyRoutes fails Playwright's first route installation, as a broken
// CDP session would.
class FlakyRoutes extends BrowserManager {
  private failures = 1;
  protected override installRoute(page: Page, handler: Parameters<Page["route"]>[1]): Promise<unknown> {
    if (this.failures-- > 0) return Promise.reject(new Error("injected route failure"));
    return super.installRoute(page, handler);
  }
}

// guardFailureCheck: when Playwright's guard cannot be installed, open
// fails without loading anything, and a retry guards the page again.
async function guardFailureCheck(window: () => BrowserWindow | null, egress: EgressSetup, port: number): Promise<void> {
  const events: string[] = [];
  const flaky = new FlakyRoutes(window, (event) => events.push(event.event), egress);
  const call = (id: string, action: string, extra: Partial<BrowserRequest>): Promise<BrowserReply> =>
    flaky.execute({ event: "browser/request", id, sessionId: "smoke-flaky", action, ...extra });
  try {
    const failed = await call("flaky-1", "open", { url: `http://site-a.test:${port}/` });
    if (failed.ok || !failed.error?.includes("injected route failure")) {
      throw new Error(`open went ahead without the navigation guard: ${JSON.stringify(failed)}`);
    }
    const retry = await call("flaky-2", "open", { url: `http://site-a.test:${port}/` });
    if (!retry.ok) throw new Error(`open after a guard failure: ${retry.error}`);
    const snapshot = await call("flaky-snapshot", "snapshot", {});
    if (!snapshot.ok || !events.includes("browser/activity")) {
      throw new Error("browser tool activity was not reported to the UI");
    }
    const away = await call("flaky-3", "click", { selector: "#away" });
    const result = away.result as { url?: string; blocked_navigation?: string } | undefined;
    if (!away.ok || !result?.blocked_navigation?.includes("site-b.test") || !result.url?.includes("site-a.test")) {
      throw new Error(`a link left the site after a guard failure: ${JSON.stringify(away)}`);
    }
  } finally {
    await flaky.stop();
  }
}

export async function runBrowserSmoke(
  browsers: BrowserManager,
  window: () => BrowserWindow | null,
  egress: EgressSetup,
): Promise<void> {
  let loopbackHits = 0;
  let rebindHits = 0;
  const server = createServer((_req, res) => {
    const host = (_req.headers.host ?? "").split(":")[0];
    if (host === "rebind.test") {
      // Reached only if a public-looking name got through to this machine.
      rebindHits++;
      res.writeHead(200, { "Content-Type": "text/html", "Access-Control-Allow-Origin": "*" });
      res.end("<title>rebind</title>reached");
      return;
    }
    if (_req.url === "/download") {
      res.writeHead(200, { "Content-Type": "text/plain", "Content-Disposition": "attachment; filename=report.txt" });
      res.end("download fixture");
      return;
    }
    if (_req.url === "/popup") {
      res.writeHead(200, { "Content-Type": "text/html" });
      res.end(
        `<html><body><h1>Popup tab</h1><p></p><button id="close-popup" onclick="window.close()">Close popup</button><script>document.querySelector('p').textContent=document.cookie;if(window.opener)window.opener.postMessage('popup-ready','*')</script></body></html>`,
      );
      return;
    }
    if (_req.url === "/capabilities") {
      res.writeHead(200, { "Content-Type": "text/html" });
      res.end(`<html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body style="min-height:2000px"><h1>Capabilities</h1>
      <iframe id="content-frame" srcdoc='<label>Frame name<input aria-label="Frame name"></label><label><input type="checkbox">Accept</label><output id="frame-capabilities"></output><script>document.getElementById(&#39;frame-capabilities&#39;).textContent=[typeof window.paladin,typeof require,typeof process].join()</script>'></iframe>
      <button id="prompt" onclick="document.querySelector('output').textContent=String(prompt('Your name?','default'))">Prompt</button><output></output>
      <button id="confirm" onclick="document.getElementById('confirmed').textContent=String(confirm('Continue?'))">Confirm</button><output id="confirmed"></output>
      <div draggable="true" id="drag" ondragstart="event.dataTransfer.setData('text/plain','moved')">Drag</div>
      <div id="drop" ondragover="event.preventDefault()" ondrop="event.preventDefault();this.textContent=event.dataTransfer.getData('text/plain')" style="height:80px">Drop</div>
      <button id="log" onclick="console.log('diagnostic fixture');fetch('/missing?token=fixture')">Log</button>
      <label>Upload<input type="file" id="upload" onchange="this.files[0].text().then(text=>document.getElementById('upload-result').textContent=text)"></label><output id="upload-result"></output><a id="download" href="/download" download>Download</a><button id="popup" onclick="window.open('/popup','fixture-popup')">Open popup</button><output id="popup-result"></output><script>window.addEventListener('message',e=>{if(e.data==='popup-ready')document.getElementById('popup-result').textContent='opener connected'})</script><p id="end" style="margin-top:1200px">Page end</p></body></html>`);
      return;
    }
    if (_req.url?.startsWith("/missing")) {
      res.writeHead(404);
      res.end("missing");
      return;
    }
    if (_req.url === "/redirect-rebind") {
      res.writeHead(302, { Location: `http://rebind.test:${(server.address() as AddressInfo).port}/probe-redirect` });
      res.end();
      return;
    }
    if (_req.url?.startsWith("/probe")) {
      // Reached only if a web page got through to "this machine".
      if (host === "127.0.0.1") loopbackHits++;
      res.writeHead(200, { "Content-Type": "text/plain", "Access-Control-Allow-Origin": "*" });
      res.end("probe");
      return;
    }
    if (host === "site-a.test" || host === "site-b.test") {
      const port = (server.address() as AddressInfo).port;
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
      res.end(
        `<html><head><title>${host}</title></head><body><h1>Welcome to ${host}</h1>` +
          `<a id="same" href="http://sub.${host}:${port}/">sub</a>` +
          `<a id="away" href="http://site-b.test:${port}/">Other site</a>` +
          `<button id="blank-popup" onclick="const p=window.open('about:blank');p.document.body.innerHTML='<h1>Blank popup</h1>';p.fetch('http://127.0.0.1:${port}/probe-popup').catch(()=>{})">Blank popup</button>` +
          `<img id="self" src="/probe-self"><img id="redir" src="/redirect-rebind"><output id="loop"></output><output id="rebind"></output>` +
          `<script>fetch("http://127.0.0.1:${port}/probe-loop").then(()=>{document.getElementById("loop").textContent="reached"}).catch(()=>{document.getElementById("loop").textContent="blocked"});` +
          `fetch("http://rebind.test:${port}/probe-rebind").then(()=>{document.getElementById("rebind").textContent="reached"}).catch(()=>{document.getElementById("rebind").textContent="blocked"})</script>` +
          `</body></html>`,
      );
      return;
    }
    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
    res.end(
      `<html><body><h1>Paladin browser smoke</h1><label>Name <input aria-label="Name"></label><button onclick="document.querySelector('output').textContent='Hello '+document.querySelector('input').value">Greet</button><output></output><p id="cookies"></p><script>document.getElementById("cookies").textContent = document.cookie</script><a id="route-link" href="${_req.url === "/" ? "/other" : "/"}">Switch page</a><button id="center-target" style="position:fixed;left:50%;top:50%;transform:translate(-50%,-50%)" onclick="document.querySelector('output').textContent='Picker leaked a click'">Select me</button></body></html>`,
    );
  });
  await new Promise<void>((resolve, reject) =>
    server.listen(0, "127.0.0.1", (error?: Error) => (error ? reject(error) : resolve())),
  );
  const port = (server.address() as AddressInfo).port;
  const call = async (sessionId: string, action: string, extra: Partial<BrowserRequest> = {}) => {
    const reply = await browsers.execute({
      event: "browser/request",
      id: `${sessionId}-${action}`,
      sessionId,
      action,
      ...extra,
    });
    if (!reply.ok) throw new Error(`browser ${sessionId} ${action}: ${reply.error ?? "failed"}`);
    return reply;
  };
  try {
    // Personal sign-ins must never be visible to either agent chat.
    const fixtureURL = `http://127.0.0.1:${port}/`;
    await session.fromPartition("persist:paladin-sites").cookies.set({
      url: fixtureURL,
      name: "personal_fixture",
      value: "personal-secret-fixture",
    });
    await session.fromPartition("paladin-browser-smoke-a").cookies.set({
      url: fixtureURL,
      name: "agent_fixture",
      value: "agent-a-cookie",
    });
    // The first pages open in panes that are not on screen: Playwright
    // must attach before they load (its navigation guard sees the load),
    // or Chromium holds back a hidden page's timers and it stalls.
    const started = Date.now();
    await Promise.all([
      call("smoke-a", "open", { url: `http://127.0.0.1:${port}` }),
      call("smoke-b", "open", { url: `http://127.0.0.1:${port}` }),
    ]);
    if (Date.now() - started > 15_000)
      throw new Error(`the first hidden pages took ${Date.now() - started} ms to open`);
    // Playwright reaches the pages through Electron's debugger: no
    // debugging port exists for a local process or a page to find.
    if (app.commandLine.hasSwitch("remote-debugging-port") || app.commandLine.hasSwitch("remote-debugging-pipe")) {
      throw new Error("the app was started with a Chromium debugging endpoint");
    }
    if (existsSync(path.join(app.getPath("userData"), "DevToolsActivePort"))) {
      throw new Error("DevToolsActivePort exists, so a debugging port is open");
    }
    for (const id of ["smoke-a", "smoke-b"]) {
      if (browsers.routedLoads(id)[0] !== `http://127.0.0.1:${port}/`) {
        throw new Error(
          `Playwright attached after the first load in ${id}: ${JSON.stringify(browsers.routedLoads(id))}`,
        );
      }
    }
    await call("smoke-a", "fill", { role: "textbox", name: "Name", text: "Ada" });
    await call("smoke-b", "fill", { role: "textbox", name: "Name", text: "Grace" });
    await Promise.all([
      call("smoke-a", "click", { role: "button", name: "Greet" }),
      call("smoke-b", "click", { role: "button", name: "Greet" }),
    ]);
    const a = await call("smoke-a", "snapshot");
    const b = await call("smoke-b", "snapshot");
    if (!JSON.stringify(a.result).includes("Hello Ada") || !JSON.stringify(b.result).includes("Hello Grace")) {
      throw new Error("parallel session pages did not stay isolated");
    }
    if (
      !JSON.stringify(a.result).includes("agent-a-cookie") ||
      JSON.stringify(b.result).includes("agent-a-cookie") ||
      JSON.stringify(a.result).includes("personal-secret-fixture") ||
      JSON.stringify(b.result).includes("personal-secret-fixture")
    ) {
      throw new Error("personal and per-chat agent browser cookies were not isolated");
    }
    const shot = await call("smoke-a", "screenshot");
    if (!shot.imageBase64 || shot.imageBase64.length < 100) throw new Error("screenshot was empty");
    // A key with no locator goes to the page, so page-level shortcuts work
    // without an element to target.
    await call("smoke-a", "press", { key: "Escape" });
    if (browsers.show("smoke-a")) throw new Error("a session browser was shown before the pane gave its bounds");
    browsers.setBounds({ x: 760, y: 56, width: 440, height: 620 });
    if (!browsers.show("smoke-a")) throw new Error("a session browser did not show in the pane");
    const immediateCancel = browsers.pick("smoke-a");
    await browsers.cancelPick("smoke-a");
    if ((await immediateCancel) !== null) throw new Error("immediately cancelled picker returned a selection");
    const escapeCancel = browsers.pick("smoke-a");
    await call("smoke-a", "wait", { selector: "[data-paladin-picker]" });
    await call("smoke-a", "press", { key: "Escape" });
    if ((await escapeCancel) !== null) throw new Error("Escape did not cancel the picker");
    const selection = browsers.pick("smoke-a");
    await call("smoke-a", "click", { selector: "[data-paladin-picker]" });
    const element = await selection;
    if (
      element?.selector !== "#center-target" ||
      element.tag !== "button" ||
      element.text !== "Select me" ||
      element.label !== "" ||
      element.url !== `http://127.0.0.1:${port}/`
    ) {
      throw new Error("element picker did not return a page locator and URL");
    }
    if (JSON.stringify((await call("smoke-a", "snapshot")).result).includes("Picker leaked a click")) {
      throw new Error("element picker activated the page control");
    }
    const cancelled = browsers.pick("smoke-a");
    await call("smoke-a", "wait", { selector: "[data-paladin-picker]" });
    await call("smoke-a", "click", { selector: "[data-paladin-annotation-root] .badge" });
    await call("smoke-a", "fill", {
      selector: "[data-paladin-annotation-root] textarea",
      text: "Make the button larger",
    });
    if (browsers.getNotes("smoke-a").length) {
      throw new Error("unsaved editor text was exposed as a comment");
    }
    await call("smoke-a", "click", { selector: "[data-paladin-annotation-root] .save" });
    for (let attempt = 0; attempt < 20 && browsers.getNotes("smoke-a").length === 0; attempt++) {
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    if (browsers.getNotes("smoke-a")[0]?.comment !== "Make the button larger" || browsers.getNotes("smoke-b").length) {
      throw new Error("floating editor did not save a session-scoped comment");
    }
    await browsers.cancelPick("smoke-a");
    if ((await cancelled) !== null) throw new Error("cancelled element picker returned a selection");
    await call("smoke-a", "click", { selector: "#route-link" });
    await call("smoke-a", "click", { selector: "#route-link" });
    await call("smoke-a", "wait", { selector: "[data-paladin-annotation-root] .badge" });
    await call("smoke-a", "reload");
    await call("smoke-a", "wait", { selector: "[data-paladin-annotation-root] .badge" });
    await browsers.clearNotes("smoke-a");
    if (browsers.getNotes("smoke-a").length) throw new Error("passed comments were not cleared");
    await call("smoke-a", "open", { url: `http://127.0.0.1:${port}/capabilities` });
    const frames = await call("smoke-a", "frames");
    if (!JSON.stringify(frames.result).includes("#content-frame")) throw new Error("iframe selectors are missing");
    await call("smoke-a", "fill", { framePath: ["#content-frame"], role: "textbox", name: "Frame name", text: "Ada" });
    await call("smoke-a", "check", { framePath: ["#content-frame"], role: "checkbox", name: "Accept" });
    const frame = await call("smoke-a", "snapshot", { framePath: ["#content-frame"] });
    if (!JSON.stringify(frame.result).includes("Ada") || !JSON.stringify(frame.result).includes("checked"))
      throw new Error("iframe interaction failed");
    if (!JSON.stringify(frame.result).includes("undefined,undefined,undefined"))
      throw new Error("agent browser iframe exposed desktop or Node capabilities");
    await call("smoke-a", "uncheck", { framePath: ["#content-frame"], role: "checkbox", name: "Accept" });
    await call("smoke-a", "drag", { selector: "#drag", targetSelector: "#drop" });
    await call("smoke-a", "wait", { selector: "#drop:has-text('moved')" });
    const prompt = await call("smoke-a", "click", { selector: "#prompt" });
    if (!JSON.stringify(prompt.result).includes("Your name?"))
      throw new Error(
        `dialog inspection: ${JSON.stringify(prompt.result)} diagnostics: ${JSON.stringify((await call("smoke-a", "diagnostics")).result)}`,
      );
    await call("smoke-a", "dialog", { accept: true, text: "Grace" });
    await call("smoke-a", "wait", { selector: "output:has-text('Grace')" });
    const dismissedPrompt = await call("smoke-a", "click", { selector: "#prompt" });
    if (!JSON.stringify(dismissedPrompt.result).includes("Your name?"))
      throw new Error("prompt was not reported before dismissal");
    await call("smoke-a", "dialog", { accept: false });
    await call("smoke-a", "wait", { selector: "output:has-text('null')" });
    const confirm = await call("smoke-a", "click", { selector: "#confirm" });
    if (!JSON.stringify(confirm.result).includes("Continue?")) throw new Error("confirm dialog was not reported");
    await call("smoke-a", "dialog", { accept: false });
    await call("smoke-a", "wait", { selector: "#confirmed:has-text('false')" });
    await call("smoke-a", "click", { selector: "#log" });
    const diagnostic = await call("smoke-a", "diagnostics");
    if (!JSON.stringify(diagnostic.result).includes("diagnostic fixture"))
      throw new Error("console messages were not retained");
    if (JSON.stringify(diagnostic.result).includes("token=fixture"))
      throw new Error("network diagnostics retained a query string");
    await call("smoke-a", "viewport", { width: 390, height: 844, mobile: true });
    await call("smoke-a", "scroll", { deltaY: 500 });
    await call("smoke-a", "scroll", { selector: "#end" });
    const mobileShot = await call("smoke-a", "screenshot");
    const mobileMetrics = mobileShot.result as { width: number; height: number };
    if (mobileMetrics.width !== 390 || mobileMetrics.height !== 844)
      throw new Error("mobile viewport metrics were not applied");
    await call("smoke-a", "viewport", { width: 1200, height: 800 });
    await call("smoke-a", "upload", {
      selector: "#upload",
      files: [{ name: "fixture.txt", mimeType: "text/plain", data: Buffer.from("upload fixture").toString("base64") }],
    });
    await call("smoke-a", "wait", { selector: "#upload-result:has-text('upload fixture')" });
    await call("smoke-a", "click", { selector: "#download" });
    let downloaded: { id: string; state: string }[] = [];
    for (let attempt = 0; attempt < 40; attempt++) {
      downloaded = ((await call("smoke-a", "downloads")).result as { downloads: typeof downloaded }).downloads;
      if (downloaded.some((file) => file.state === "completed")) break;
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    const complete = downloaded.find((file) => file.state === "completed");
    if (!complete) throw new Error("download did not finish");
    const bytes = await call("smoke-a", "download", { downloadId: complete.id });
    if (Buffer.from(bytes.fileBase64 ?? "", "base64").toString() !== "download fixture")
      throw new Error("download bytes changed");
    const foreignDownload = await browsers.execute({
      event: "browser/request",
      id: "foreign-download",
      sessionId: "smoke-b",
      action: "download",
      downloadId: complete.id,
    });
    if (foreignDownload.ok) throw new Error("a session read another session's download");
    const firstTabs = (await call("smoke-a", "tabs")).result as { tabs: { id: string }[] };
    const original = firstTabs.tabs[0]?.id;
    if (!original) throw new Error("the browser reported no initial tab");
    const secondTab = await call("smoke-a", "new_tab", { url: `http://127.0.0.1:${port}/popup` });
    const secondId = (secondTab.result as { tab_id: string }).tab_id;
    const cookieTab = await call("smoke-a", "snapshot");
    if (!JSON.stringify(cookieTab.result).includes("agent-a-cookie"))
      throw new Error("tabs did not share the session profile");
    const foreign = await browsers.execute({
      event: "browser/request",
      id: "foreign-tab",
      sessionId: "smoke-b",
      action: "snapshot",
      tabId: secondId,
    });
    if (foreign.ok) throw new Error("a session controlled another session's tab");
    await call("smoke-a", "close_tab", { tabId: secondId });
    await call("smoke-a", "switch_tab", { tabId: original });
    await call("smoke-a", "click", { selector: "#popup" });
    await call("smoke-a", "wait", { role: "heading", name: "Popup tab" });
    const popupTabs = (await call("smoke-a", "tabs")).result as { tabs: { id: string; active: boolean }[] };
    if (popupTabs.tabs.length !== 2) throw new Error("popup did not become an agent browser tab");
    await call("smoke-a", "wait", { tabId: original, selector: "#popup-result:has-text('opener connected')" });
    await browsers.execute({
      event: "browser/request",
      id: "close-popup",
      sessionId: "smoke-a",
      action: "click",
      selector: "#close-popup",
    });
    const afterClose = await call("smoke-a", "tabs");
    if ((afterClose.result as { tabs: unknown[] }).tabs.length !== 1)
      throw new Error("self-closed popup left a dead tab");
    await call("smoke-a", "handoff");
    const forbidden = await browsers.execute({
      event: "browser/request",
      id: "under-user-control",
      sessionId: "smoke-a",
      action: "click",
      selector: "#log",
    });
    if (forbidden.ok || !forbidden.error?.includes("user control"))
      throw new Error("agent actions bypassed user handoff");
    await call("smoke-a", "reload", { fromUser: true });
    browsers.setControl("smoke-a", "agent");
    await call("smoke-a", "snapshot");
    const first = await call("smoke-first", "new_tab", { url: fixtureURL });
    if ((first.result as { tabs: unknown[] }).tabs.length !== 1)
      throw new Error("new_tab created an extra empty initial tab");
    await call("smoke-first", "close");
    await call("smoke-dialog-close", "open", { url: `${fixtureURL}capabilities` });
    const closingPrompt = await call("smoke-dialog-close", "click", { selector: "#prompt" });
    if (!JSON.stringify(closingPrompt.result).includes("Your name?"))
      throw new Error("prompt was not pending before page close");
    await call("smoke-dialog-close", "close");
    await call("smoke-dialog-close", "open", { url: `${fixtureURL}capabilities` });
    const reopenedPrompt = await call("smoke-dialog-close", "click", { selector: "#prompt" });
    if (!JSON.stringify(reopenedPrompt.result).includes("Your name?"))
      throw new Error("reopened page retained a stale prompt receiver");
    await call("smoke-dialog-close", "dialog", { accept: true, text: "Reopened" });
    await call("smoke-dialog-close", "wait", { selector: "output:has-text('Reopened')" });
    await call("smoke-dialog-close", "close");
    // A web site: it opens, stays on its own site, and cannot reach this
    // machine. site-a.test and site-b.test are mapped to the loopback
    // server above, so nothing leaves the machine.
    const opened = await call("smoke-web", "open", { url: `http://site-a.test:${port}/` });
    if (!JSON.stringify(opened.result).includes("site-a.test")) throw new Error("web site did not open");
    await call("smoke-web", "wait", { selector: "#loop:has-text('blocked')" });
    const settled = await call("smoke-web", "wait", { selector: "#rebind:has-text('blocked')" });
    if (loopbackHits !== 0) throw new Error("a web page reached the local machine");
    // rebind.test looks public but resolves to this machine: refused for
    // a fetch, after a redirect and as a page of its own.
    if (rebindHits !== 0) throw new Error("a public-looking name reached the local machine");
    if (!JSON.stringify([opened.result, settled.result]).includes("rebind.test: rebind.test resolves to 127.0.0.1")) {
      throw new Error(`refused requests were not reported: ${JSON.stringify([opened.result, settled.result])}`);
    }
    await call("smoke-web", "click", { selector: "#blank-popup" });
    await call("smoke-web", "wait", { role: "heading", name: "Blank popup" });
    if (loopbackHits !== 0) throw new Error("about:blank popup reached the local machine");
    await call("smoke-web", "close_tab");
    const away = await call("smoke-web", "click", { selector: "#away" });
    const awayResult = away.result as { url?: string; blocked_navigation?: string };
    if (!awayResult.blocked_navigation?.includes("site-b.test") || !awayResult.url?.includes("site-a.test")) {
      throw new Error(`navigation to another site was not blocked and reported: ${JSON.stringify(away.result)}`);
    }
    const back = await call("smoke-web", "snapshot");
    if (JSON.stringify(back.result).includes("blocked_navigation"))
      throw new Error("a blocked link was reported twice");
    await call("smoke-web", "open", { url: `http://site-b.test:${port}/` });
    const nowB = await call("smoke-web", "snapshot");
    if (!JSON.stringify(nowB.result).includes("Welcome to site-b.test")) throw new Error("an opened site did not load");
    const rebind = await browsers.execute({
      event: "browser/request",
      id: "smoke-web-rebind",
      sessionId: "smoke-web",
      action: "open",
      url: `http://rebind.test:${port}/`,
    });
    if (rebind.ok || !rebind.error?.includes("this machine") || rebindHits !== 0) {
      throw new Error(`a page on a name resolving to this machine opened: ${JSON.stringify(rebind)}`);
    }
    const fileTry = await browsers.execute({
      event: "browser/request",
      id: "smoke-web-file",
      sessionId: "smoke-web",
      action: "open",
      url: "file:///etc/hosts",
    });
    if (fileTry.ok) throw new Error("the browser opened a file URL");
    await guardFailureCheck(window, egress, port);
    if (process.env.PALADIN_BROWSER_LIVE_TEST === "1")
      await browserLiveCheck(browsers, `http://127.0.0.1:${port}/capabilities`);
    browsers.show(null);
    const windowsBeforeClose = BrowserWindow.getAllWindows().length;
    browsers.windowClosed();
    if (BrowserWindow.getAllWindows().length !== 1 || windowsBeforeClose < 4) {
      throw new Error("closing the app window left browser parking windows alive");
    }
  } finally {
    await browsers.stop();
    await new Promise<void>((resolve) => server.close(() => resolve()));
  }
}
