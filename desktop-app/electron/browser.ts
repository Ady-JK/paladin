// Session-scoped local browser views controlled by the Playwright CDP client.
// Hidden views stay alive and automatable while other sessions are visible.
import { createRequire } from "node:module";
import { randomUUID } from "node:crypto";
import path from "node:path";
import { BrowserWindow, session, WebContentsView, type WebPreferences, type WebContents } from "electron";
import type { Browser, Page } from "@playwright/test";
import { BrowserPageActivity, browserFrames, browserLocator, browserRoot } from "./browserActions";
import { BrowserTransfers, MAX_BROWSER_TRANSFER } from "./browserTransfers";
import { navigationAllowed, requestAllowed, siteKey, webBrowserUrl } from "./browserPolicy";
import { EgressGuard, type Resolved } from "./browserEgress";
import { DebuggerHub, type CdpTransport } from "./cdpBridge";
import { renderBrowserAnnotationOverlay, type BrowserAnnotation } from "./browserAnnotationOverlay";
import { BrowserRequestQueue } from "./browserRequests";
import { pickBrowserElement } from "./browserPicker";
import { registerBrowserPrompt } from "./browserPrompt";
import {
  type BrowserRequest,
  type BrowserReply,
  type BrowserState,
  type BrowserBounds,
  type BrowserElement,
} from "../contracts/browser";

export type { BrowserRequest, BrowserReply, BrowserState, BrowserBounds, BrowserElement } from "../contracts/browser";
type BrowserOutput = Omit<BrowserReply, "id" | "ok">;

type Entry = {
  attaching: Promise<void> | null;
  popup: boolean;
  openerURL: string;
  activity: BrowserPageActivity | null;
  contents: WebContents;
  view: WebContentsView;
  parking: BrowserWindow;
  page: Page | null;
  targetId: string;
  url: string;
  attached: boolean;
  binding: string;
  // sites are the hosts explicitly opened in this session; the page may
  // navigate within them.
  sites: Set<string>;
  // blocked is a navigation the policy refused since the last action.
  blocked: string;
  // egress is the session's proxy; network settles once the session
  // sends everything through it.
  egress: EgressGuard;
  network: Promise<void>;
  // routed lists the page loads the Playwright guard saw (newest last).
  routed: string[];
  // refused are proxy refusals not yet reported to the agent.
  refused: { host: string; reason: string }[];
};
// EgressSetup replaces name resolution for the smoke (see main.ts).
export type EgressSetup = { lookup?: (host: string) => Promise<Resolved[]>; trusted?: ReadonlySet<string> };
type BrowserGroup = {
  transfers: BrowserTransfers;
  active: string;
  ids: string[];
  sites: Set<string>;
  control: "agent" | "user";
  jar: ReturnType<typeof session.fromPartition>;
  egress: EgressGuard;
  network: Promise<void>;
  privateNetwork: boolean;
};
type RouteHandler = Parameters<Page["route"]>[1];
type PlaywrightCore = { chromium: { connectOverCDP(transport: CdpTransport): Promise<Browser> } };

const sessionName = /^[A-Za-z0-9_-]{1,128}$/;
const maxImageBytes = 4 << 20;
// A browser page the agent has not touched for this long goes back to
// normal background throttling; without it every left-open tab kept its
// timers and animations at full speed in a hidden window.
const IDLE_THROTTLE_MS = 60_000;

export class BrowserManager {
  private readonly entries = new Map<string, Entry>();
  private readonly groups = new Map<string, BrowserGroup>();
  private readonly owners = new Map<string, string>();
  private readonly guarded = new WeakSet<Page>();
  private readonly requests = new BrowserRequestQueue((request) => this.dispatch(request));
  private readonly idleTimers = new Map<string, NodeJS.Timeout>();
  private visible: string | null = null;
  private bounds: BrowserBounds | null = null;
  private browser: Browser | null = null;
  private connecting: Promise<Browser> | null = null;
  // Playwright reaches the agent's pages through Electron's debugger, not a
  // debugging port (cdpBridge.ts).
  private readonly hub = new DebuggerHub();
  private readonly picks = new Map<
    string,
    { page: Page; cancelEvent: string; done?: Promise<BrowserElement | null> }
  >();
  private readonly annotations = new Map<string, BrowserAnnotation[]>();
  private privateNetwork = false;

  constructor(
    private readonly window: () => BrowserWindow | null,
    private readonly emitState: (event: BrowserState) => void,
    private readonly egress: EgressSetup = {},
  ) {}

  private active(id: string): string {
    return this.groups.get(id)?.active ?? id;
  }
  private owner(id: string): string {
    return this.owners.get(id) ?? id;
  }
  private tabList(id: string): NonNullable<BrowserState["tabs"]> {
    const group = this.groups.get(id);
    return (group?.ids ?? []).flatMap((tab) => {
      const entry = this.entries.get(tab);
      return entry && !entry.contents.isDestroyed()
        ? [
            {
              id: tab,
              url: entry.contents.getURL(),
              title: entry.contents.getTitle() || "New tab",
              active: group?.active === tab,
            },
          ]
        : [];
    });
  }
  private state(event: BrowserState): void {
    const owner = this.owner(event.sessionId);
    const group = this.groups.get(owner);
    if (event.event === "browser/closed" && group?.ids.length) event = { ...event, event: "browser/tabs" };
    if (event.event === "browser/navigated" && group && group.active !== event.sessionId)
      event = { ...event, event: "browser/tabs", url: undefined };
    this.emitState({
      ...event,
      dialog: group ? (this.entries.get(group.active)?.activity?.pendingDialog() ?? null) : null,
      tabId: event.sessionId,
      sessionId: owner,
      tabs: this.tabList(owner),
      control: group?.control ?? "agent",
    });
  }
  show(id: string | null): boolean {
    return this.showPage(id ? this.active(id) : null);
  }
  getNotes(id: string): BrowserAnnotation[] {
    return this.getPageNotes(this.active(id));
  }
  clearNotes(id: string): Promise<void> {
    return this.clearPageNotes(this.active(id));
  }
  pick(id: string): Promise<BrowserElement | null> {
    return this.pickPage(this.active(id));
  }
  cancelPick(id: string): Promise<void> {
    return this.cancelPagePick(this.active(id));
  }
  setControl(id: string, control: "agent" | "user"): boolean {
    const group = this.groups.get(id);
    if (!group) return false;
    group.control = control;
    this.state({ event: "browser/control", sessionId: group.active });
    return true;
  }
  drop(id: string): void {
    const group = this.groups.get(id);
    if (!group) return;
    for (const tab of [...group.ids]) this.dropPage(tab);
  }
  private async dispatch(req: BrowserRequest): Promise<BrowserOutput> {
    if (!sessionName.test(req.sessionId)) throw new Error("invalid browser session id");
    let group = this.groups.get(req.sessionId);
    if (!group && req.action === "open" && req.url && webBrowserUrl(req.url)) {
      this.ensure(req.sessionId);
      group = this.groups.get(req.sessionId);
    }
    if (group && typeof req.privateNetwork === "boolean") group.privateNetwork = req.privateNetwork;
    if (req.action === "tabs")
      return { result: { tabs: this.tabList(req.sessionId), control: group?.control ?? "agent" } };
    if (req.action === "handoff") {
      if (!this.setControl(req.sessionId, "user")) throw new Error("open a browser page before handing off");
      return {
        result: {
          control: "user",
          note: "Browser handed to the user. Stop browser actions and wait for the user's reply. The user returns control from the browser toolbar.",
        },
      };
    }
    if (group?.control === "user" && !req.fromUser)
      throw new Error("Browser is under user control. Wait for the user to return control from the toolbar.");
    if (req.action === "close") {
      this.drop(req.sessionId);
      return { result: { closed: true } };
    }
    if (req.action === "new_tab") {
      if (!req.url || !webBrowserUrl(req.url)) throw new Error("new_tab requires an http(s) URL without credentials");
      if (!group) return this.dispatch({ ...req, action: "open" });
      this.ensure(req.sessionId);
      group = this.groups.get(req.sessionId)!;
      if (group.ids.length >= 12) throw new Error("browser has twelve tabs; close one first");
      await this.cancelPagePick(group.active);
      const id = randomUUID();
      this.owners.set(id, req.sessionId);
      group.ids.push(id);
      const shown = !!this.visible && this.owner(this.visible) === req.sessionId;
      group.active = id;
      const result = await this.perform({ ...req, sessionId: id, action: "open" });
      if (shown) this.showPage(id);
      this.state({ event: "browser/tabs", sessionId: id });
      return { ...result, result: { ...(result.result as object), tab_id: id, tabs: this.tabList(req.sessionId) } };
    }
    const id = req.tabId ?? group?.active ?? req.sessionId;
    if (req.tabId && !group?.ids.includes(req.tabId)) throw new Error("tab_id does not belong to this session");
    if (req.action === "switch_tab") {
      if (!group || !req.tabId) throw new Error("switch_tab requires tab_id from tabs");
      const shown = !!this.visible && this.owner(this.visible) === req.sessionId;
      await this.cancelPagePick(group.active);
      group.active = id;
      if (shown) this.showPage(id);
      this.state({ event: "browser/navigated", sessionId: id, url: this.entries.get(id)?.view.webContents.getURL() });
      return { result: { tab_id: id, tabs: this.tabList(req.sessionId) } };
    }
    if (req.action === "close_tab") {
      if (!group) throw new Error("browser has no tabs");
      const shown = !!this.visible && this.owner(this.visible) === req.sessionId;
      this.dropPage(id);
      if (shown && this.groups.has(req.sessionId)) this.showPage(this.active(req.sessionId));
      return { result: { tabs: this.tabList(req.sessionId) } };
    }
    this.touch(id);
    const output = await this.perform({ ...req, sessionId: id });
    return {
      ...output,
      result: {
        ...(output.result as object),
        tab_id: id,
        active_tab_id: this.groups.get(req.sessionId)?.active,
        tabs: this.tabList(req.sessionId),
      },
    };
  }

  // setPrivateNetwork follows the user's switch for requests the core did
  // not send (a URL typed in the pane).
  setPrivateNetwork(on: boolean): void {
    this.privateNetwork = on;
    for (const group of this.groups.values()) group.privateNetwork = on;
  }

  // routedLoads lists the page loads Playwright's navigation guard saw in
  // a session, oldest first.
  routedLoads(sessionId: string): string[] {
    return [...(this.entries.get(sessionId)?.routed ?? [])];
  }

  // touch re-arms full-speed execution for a page the agent is using,
  // then lets it throttle once the action burst is over.
  private touch(sessionId: string): void {
    const entry = this.entries.get(sessionId);
    if (!entry) return;
    try {
      entry.view.webContents.setBackgroundThrottling(false);
    } catch {
      return; // page already gone
    }
    const previous = this.idleTimers.get(sessionId);
    if (previous) clearTimeout(previous);
    const timer = setTimeout(() => {
      this.idleTimers.delete(sessionId);
      const live = this.entries.get(sessionId);
      if (!live) return;
      try {
        live.view.webContents.setBackgroundThrottling(true);
      } catch {
        // already gone
      }
    }, IDLE_THROTTLE_MS);
    this.idleTimers.set(sessionId, timer);
  }

  // Same-session actions stay ordered; different sessions run concurrently.
  execute(request: BrowserRequest): Promise<BrowserReply> {
    this.touch(request.sessionId);
    return this.requests.execute(request);
  }

  showPage(sessionId: string | null): boolean {
    const win = this.window();
    if (!win) return false;
    if (sessionId && this.visible === sessionId && this.entries.get(sessionId)?.attached) {
      this.layout();
      return true;
    }
    if (this.visible) {
      const old = this.entries.get(this.visible);
      if (old?.attached) {
        try {
          win.contentView.removeChildView(old.view);
        } catch {
          /* window closing */
        }
        old.parking.contentView.addChildView(old.view);
        old.view.setBounds({ x: 0, y: 0, width: 1200, height: 800 });
        old.attached = false;
      }
    }
    this.visible = null;
    if (!sessionId) return true;
    const entry = this.entries.get(sessionId);
    // Without the pane's bounds the page would cover the app at its
    // parking size; it stays parked until the pane reports where it is.
    if (!entry || !this.bounds) return false;
    entry.parking.contentView.removeChildView(entry.view);
    win.contentView.addChildView(entry.view);
    entry.attached = true;
    this.visible = sessionId;
    this.touch(sessionId);
    this.layout();
    return true;
  }

  // visibleView is the agent browser's page while it is on screen, so the
  // app can freeze it to a still when an overlay needs to draw over it.
  visibleView(): WebContentsView | null {
    const entry = this.visible ? this.entries.get(this.visible) : undefined;
    return entry?.attached ? entry.view : null;
  }

  setBounds(bounds: BrowserBounds): boolean {
    const valid =
      [bounds.x, bounds.y, bounds.width, bounds.height].every(Number.isFinite) &&
      bounds.width >= 0 &&
      bounds.height >= 0;
    if (!valid) return false;
    this.bounds = bounds;
    this.layout();
    return true;
  }

  layout(): void {
    const entry = this.visible ? this.entries.get(this.visible) : undefined;
    if (!entry || !this.bounds) return;
    const b = this.bounds;
    const zoom = this.window()?.webContents.getZoomFactor() ?? 1;
    entry.view.setBounds({
      x: Math.round(b.x * zoom),
      y: Math.round(b.y * zoom),
      width: Math.max(1, Math.round(b.width * zoom)),
      height: Math.max(1, Math.round(b.height * zoom)),
    });
  }

  dropPage(sessionId: string): void {
    const entry = this.entries.get(sessionId);
    if (!entry) return;
    const idle = this.idleTimers.get(sessionId);
    if (idle) {
      clearTimeout(idle);
      this.idleTimers.delete(sessionId);
    }
    entry.activity?.close();
    void this.cancelPagePick(sessionId);
    if (this.visible === sessionId) {
      if (entry.contents.isDestroyed()) this.visible = null;
      else this.showPage(null);
    }
    this.entries.delete(sessionId);
    this.hub.unregister(entry.contents);
    try {
      (entry.contents as { destroy?: () => void }).destroy?.();
    } catch {
      /* already gone */
    }
    try {
      entry.parking.destroy();
    } catch {
      /* already gone */
    }
    const owner = this.owner(sessionId);
    const group = this.groups.get(owner);
    this.annotations.delete(sessionId);
    if (group) {
      group.ids = group.ids.filter((id) => id !== sessionId);
      if (group.active === sessionId) group.active = group.ids[0] ?? "";
      if (!group.ids.length) {
        group.transfers.close();
        void group.egress.close();
        void group.jar.clearStorageData().catch(() => undefined);
        void group.jar.clearCache().catch(() => undefined);
        this.groups.delete(owner);
      }
    }
    this.state({ event: group?.ids.length ? "browser/tabs" : "browser/closed", sessionId });
    this.owners.delete(sessionId);
  }

  windowClosed(): void {
    this.visible = null;
    this.bounds = null;
    for (const id of [...this.entries.keys()]) this.dropPage(id);
    this.annotations.clear();
  }

  async stop(): Promise<void> {
    for (const id of [...this.entries.keys()]) this.dropPage(id);
    await this.connecting?.catch(() => undefined);
    await this.browser?.close().catch(() => undefined);
    this.browser = null;
  }

  getPageNotes(sessionId: string): BrowserAnnotation[] {
    return (this.annotations.get(sessionId) ?? []).filter((note) => note.comment.trim()).map((note) => ({ ...note }));
  }

  async clearPageNotes(sessionId: string): Promise<void> {
    if (!this.entries.has(sessionId)) return;
    this.annotations.delete(sessionId);
    await this.renderAnnotations(sessionId);
    this.publishAnnotationCount(sessionId);
  }

  private publishAnnotationCount(sessionId: string): void {
    this.state({ event: "browser/annotations", sessionId, count: this.getPageNotes(sessionId).length });
  }

  private async renderAnnotations(sessionId: string): Promise<void> {
    const entry = this.entries.get(sessionId);
    if (!entry?.page || !entry.binding) return;
    await entry.page.evaluate(renderBrowserAnnotationOverlay, {
      notes: this.annotations.get(sessionId) ?? [],
      binding: entry.binding,
    });
  }

  private async annotationMessage(sessionId: string, message: unknown): Promise<void> {
    if (!message || typeof message !== "object") return;
    const data = message as { action?: unknown; id?: unknown; comment?: unknown };
    if (typeof data.id !== "string") return;
    const notes = this.annotations.get(sessionId);
    const note = notes?.find((item) => item.id === data.id);
    if (!note) return;
    if (data.action === "save" && typeof data.comment === "string" && data.comment.trim().length <= 10000) {
      note.comment = data.comment.trim();
    } else if (data.action === "remove") {
      notes!.splice(notes!.indexOf(note), 1);
      await this.renderAnnotations(sessionId);
    } else {
      return;
    }
    this.publishAnnotationCount(sessionId);
  }

  private async addAnnotation(sessionId: string, element: BrowserElement): Promise<void> {
    const notes = this.annotations.get(sessionId) ?? [];
    if (!notes.some((note) => note.url === element.url && note.selector === element.selector)) {
      const color = notes.reduce((highest, note) => Math.max(highest, note.color), -1) + 1;
      notes.push({ ...element, id: randomUUID(), comment: "", color });
      this.annotations.set(sessionId, notes);
    }
    await this.renderAnnotations(sessionId);
  }

  // Pick through the page's own surface: the renderer cannot receive
  // pointer events from an Electron WebContentsView layered above it.
  async pickPage(sessionId: string): Promise<BrowserElement | null> {
    const entry = this.entries.get(sessionId);
    if (!entry?.page) throw new Error("Open a local page before selecting an element");
    if (this.picks.has(sessionId)) throw new Error("Element selection is already active");
    const page = entry.page;
    const cancelEvent = `paladin-cancel-pick-${randomUUID()}`;
    const active: { page: Page; cancelEvent: string; done?: Promise<BrowserElement | null> } = { page, cancelEvent };
    this.picks.set(sessionId, active);
    try {
      const done = page.evaluate(pickBrowserElement, cancelEvent);
      active.done = done;
      const element = await done;
      if (element) await this.addAnnotation(sessionId, element);
      return element;
    } finally {
      this.picks.delete(sessionId);
    }
  }

  async cancelPagePick(sessionId: string): Promise<void> {
    const active = this.picks.get(sessionId);
    if (!active) return;
    // A rapid toggle can arrive before the page has installed its
    // overlay and cancel listener. Wait for that setup before signalling.
    await active.page
      .locator("[data-paladin-picker]")
      .waitFor({ state: "attached", timeout: 5000 })
      .catch(() => undefined);
    await active.page
      .evaluate((eventName) => window.dispatchEvent(new Event(eventName)), active.cancelEvent)
      .catch(() => undefined);
    await active.done?.catch(() => undefined);
  }

  private async perform(req: BrowserRequest): Promise<BrowserOutput> {
    if (!sessionName.test(req.sessionId)) throw new Error("invalid browser session id");

    if (req.action === "close") {
      this.dropPage(req.sessionId);
      return { result: { closed: true } };
    }
    if (req.action === "open") {
      if (!req.url || !webBrowserUrl(req.url))
        throw new Error("browser only opens http:// and https:// URLs without credentials");
      const entry = this.ensure(req.sessionId);
      entry.sites.add(siteKey(req.url));
      entry.blocked = "";
      this.state({ event: "browser/opened", sessionId: req.sessionId, url: req.url });
      await entry.network;
      // Attach Playwright before the page loads. A page in a pane that is
      // not on screen sits in a hidden window, where Chromium holds back
      // its timers and frames until Playwright (a DevTools client) attaches; a site that
      // loads from scripts would otherwise take minutes to finish.
      await this.attachPage(entry, req.sessionId);
      await this.guardNavigation(entry);
      try {
        await entry.view.webContents.loadURL(req.url);
      } catch (error) {
        throw this.openError(entry, req.url, error);
      }
      const refusedPage = this.refusedHost(entry, req.url);
      if (refusedPage) throw new Error(`could not open ${req.url}: ${refusedPage}`);
      entry.url = entry.view.webContents.getURL();
      await this.renderAnnotations(req.sessionId);
      this.publishAnnotationCount(req.sessionId);
      this.state({ event: "browser/navigated", sessionId: req.sessionId, url: entry.url });
      return { result: this.withBlocked(entry, { url: entry.url, title: await entry.page!.title() }) };
    }
    const entry = this.entries.get(req.sessionId);
    if (entry && !entry.page) await this.attachPage(entry, req.sessionId);
    if (!entry?.page) throw new Error("browser has no page; use open first");
    this.state({ event: "browser/activity", sessionId: req.sessionId, url: entry.url });
    const page = entry.page;
    const activity = entry.activity!;
    const transfers = this.groups.get(this.owner(req.sessionId))!.transfers;
    if (req.action === "downloads") return { result: { downloads: transfers.list() } };
    if (req.action === "download") return transfers.read(req.downloadId ?? "");
    if (req.action === "diagnostics")
      return { result: this.withBlocked(entry, { ...activity.diagnostics(), url: page.url() }) };
    if (req.action === "dialog") return { result: await activity.answerDialog(!!req.accept, req.text ?? "") };
    if (activity.pendingDialog())
      return {
        result: { dialog: activity.pendingDialog(), note: "Answer the dialog with action dialog before continuing." },
      };
    if (req.action === "frames") return { result: { frames: await browserFrames(page) } };
    if (req.action === "viewport") {
      if (
        !Number.isInteger(req.width) ||
        !Number.isInteger(req.height) ||
        req.width! < 240 ||
        req.width! > 3840 ||
        req.height! < 240 ||
        req.height! > 3840
      )
        throw new Error("viewport width and height must be between 240 and 3840");
      await entry.view.webContents.debugger.sendCommand("Emulation.setDeviceMetricsOverride", {
        width: req.width,
        height: req.height,
        deviceScaleFactor: 1,
        mobile: !!req.mobile,
      });
      await entry.view.webContents.debugger.sendCommand("Emulation.setTouchEmulationEnabled", {
        enabled: !!req.mobile,
      });
      return { result: { width: req.width, height: req.height, mobile: !!req.mobile } };
    }
    switch (req.action) {
      case "snapshot": {
        const snapshot = await (
          req.selector || req.role ? browserLocator(page, req) : browserRoot(page, req.framePath).locator("body")
        ).ariaSnapshot({ timeout: 15_000 });
        return {
          result: this.withBlocked(entry, {
            url: page.url(),
            title: await page.title(),
            snapshot: snapshot.slice(0, 30_000),
            truncated: snapshot.length > 30_000,
          }),
        };
      }
      case "screenshot": {
        let bytes = await page.screenshot({ type: "jpeg", quality: 75, fullPage: !!req.fullPage, timeout: 20_000 });
        if (bytes.length > maxImageBytes)
          bytes = await page.screenshot({ type: "jpeg", quality: 45, fullPage: !!req.fullPage, timeout: 20_000 });
        if (bytes.length > maxImageBytes) throw new Error("screenshot exceeds 4 MB; use a viewport screenshot");
        return {
          result: this.withBlocked(entry, {
            url: page.url(),
            ...(await page.evaluate(() => ({
              width: innerWidth,
              height: innerHeight,
              deviceScaleFactor: devicePixelRatio,
            }))),
          }),
          imageBase64: bytes.toString("base64"),
        };
      }
    }
    const completed = await activity.run(async () => {
      switch (req.action) {
        case "reload":
          await page.reload({ waitUntil: "domcontentloaded", timeout: 20_000 });
          break;
        case "back":
          await page.goBack({ waitUntil: "domcontentloaded", timeout: 20_000 });
          break;
        case "forward":
          await page.goForward({ waitUntil: "domcontentloaded", timeout: 20_000 });
          break;
        case "click":
          await browserLocator(page, req).click({ timeout: 15_000 });
          break;
        case "fill":
          await browserLocator(page, req).fill(req.text ?? "", { timeout: 15_000 });
          break;
        case "press":
          // No locator means the key goes to the page itself, so page-level
          // shortcuts work without an element to target.
          if (!req.selector && !req.role) await page.keyboard.press(req.key ?? "Enter");
          else await browserLocator(page, req).press(req.key ?? "Enter", { timeout: 15_000 });
          break;
        case "upload": {
          const files = req.files ?? [];
          if (!files.length || files.length > 8) throw new Error("upload requires one to eight files");
          const buffers = files.map((file) => ({
            name: path.basename(file.name),
            mimeType: file.mimeType,
            buffer: Buffer.from(file.data, "base64"),
          }));
          if (buffers.reduce((total, file) => total + file.buffer.length, 0) > MAX_BROWSER_TRANSFER)
            throw new Error("upload exceeds 8 MiB");
          await browserLocator(page, req).setInputFiles(buffers, { timeout: 15_000 });
          break;
        }
        case "check":
        case "uncheck":
          await browserLocator(page, req).setChecked(req.action === "check", { timeout: 15_000 });
          break;
        case "scroll":
          if (req.selector || req.role) await browserLocator(page, req).scrollIntoViewIfNeeded({ timeout: 15_000 });
          else
            await browserRoot(page, req.framePath)
              .locator("body")
              .evaluate((body, delta) => body.ownerDocument.defaultView!.scrollBy(delta.x, delta.y), {
                x: req.deltaX ?? 0,
                y: req.deltaY ?? 600,
              });
          break;
        case "drag":
          if (!req.targetSelector) throw new Error("target_selector is required for drag");
          await browserLocator(page, req).dragTo(browserRoot(page, req.framePath).locator(req.targetSelector), {
            timeout: 15_000,
          });
          break;
        case "hover":
          await browserLocator(page, req).hover({ timeout: 15_000 });
          break;
        case "select":
          await browserLocator(page, req).selectOption(req.value ?? "", { timeout: 15_000 });
          break;
        case "wait":
          await browserLocator(page, req).waitFor({ state: req.waitState ?? "visible", timeout: 20_000 });
          break;
        default:
          throw new Error(`unknown browser action ${req.action}`);
      }
    });
    if (!completed)
      return {
        result: { dialog: activity.pendingDialog(), note: "Answer the dialog with action dialog before continuing." },
      };
    entry.url = page.url();
    if (req.action === "reload" || req.action === "back" || req.action === "forward") {
      await this.renderAnnotations(req.sessionId);
    }
    this.state({ event: "browser/navigated", sessionId: req.sessionId, url: entry.url });
    return { result: this.withBlocked(entry, { url: entry.url, title: await page.title(), action: req.action }) };
  }

  // guardNavigation refuses top-level navigation off the session's sites
  // through Playwright, once per page: aborting the request itself lets
  // Playwright see the navigation end (Electron's will-navigate cancel
  // would leave it waiting) and Chromium keeps the current page. The page
  // counts as guarded only once the route is in place; until then, and
  // after a failure, Electron's own checks stay on and the next open
  // tries again.
  private async guardNavigation(entry: Entry): Promise<void> {
    const page = entry.page;
    if (!page || this.guarded.has(page)) return;
    const handler: RouteHandler = async (route) => {
      const request = route.request();
      if (request.isNavigationRequest() && request.frame() === page.mainFrame()) {
        entry.routed.push(request.url());
        if (entry.routed.length > 20) entry.routed.shift();
        if (!navigationAllowed(request.url(), entry.sites)) {
          entry.blocked = request.url();
          await route.abort("aborted").catch(() => undefined);
          return;
        }
      }
      await route.fallback().catch(() => undefined);
    };
    try {
      await this.installRoute(page, handler);
    } catch (error) {
      await page.unroute(() => true, handler).catch(() => undefined);
      if (error instanceof Error) error.message = `could not guard the page's navigation: ${error.message}`;
      throw error;
    }
    this.guarded.add(page);
  }

  // installRoute is page.route; the smoke replaces it to test a failure.
  protected installRoute(page: Page, handler: RouteHandler): Promise<unknown> {
    return page.route(() => true, handler);
  }

  // refusedHost is the proxy's reason for refusing url's own host, if it
  // did since the last check.
  private refusedHost(entry: Entry, url: string): string {
    const host = new URL(url).hostname.toLowerCase().replace(/^\[|\]$/g, "");
    const refused = entry.egress.takeRefusals();
    const own = refused.find((r) => r.host === host);
    entry.refused.push(...refused.filter((r) => r !== own));
    return own?.reason ?? "";
  }

  private openError(entry: Entry, url: string, error: unknown): Error {
    const reason = this.refusedHost(entry, url);
    if (reason) return new Error(`could not open ${url}: ${reason}`);
    return error instanceof Error ? error : new Error(String(error));
  }

  // withBlocked tells the agent, once, about a link the policy refused
  // and connections the proxy refused.
  private withBlocked(entry: Entry, result: Record<string, unknown>): Record<string, unknown> {
    const refused = [...entry.refused, ...entry.egress.takeRefusals()];
    entry.refused = [];
    const out = { ...result };
    const notes: string[] = [];
    if (entry.blocked) {
      out.blocked_navigation = entry.blocked;
      entry.blocked = "";
      notes.push(
        "The page tried to go to another site, which was blocked. Use open with that URL to add it to this session's navigation scope.",
      );
    }
    if (refused.length) {
      out.blocked_requests = [...new Map(refused.map((r) => [r.host, `${r.host}: ${r.reason}`])).values()].slice(0, 5);
      notes.push(
        "Some of the page's requests were refused because of where they lead; that part of the page may be missing.",
      );
    }
    if (notes.length) out.note = notes.join(" ");
    return out;
  }

  private ensure(
    sessionId: string,
    popupOptions?: { webContents?: WebContents; webPreferences?: WebPreferences },
    openerURL = "",
  ): Entry {
    const existing = this.entries.get(sessionId);
    if (existing) return existing;
    if (!this.window()) throw new Error("Paladin window is closed");
    const owner = this.owner(sessionId);
    let group = this.groups.get(owner);
    if (!group) {
      const jar = session.fromPartition(`paladin-browser-${owner}`);
      const sites = new Set<string>();
      const created: BrowserGroup = {
        active: sessionId,
        ids: [sessionId],
        sites,
        transfers: new BrowserTransfers(jar),
        control: "agent",
        jar,
        egress: null as unknown as EgressGuard,
        network: Promise.resolve(),
        privateNetwork: this.privateNetwork,
      };
      const egress = new EgressGuard({
        allowPrivate: () => created.privateNetwork,
        lookup: this.egress.lookup,
        trusted: this.egress.trusted,
      });
      created.egress = egress;
      created.network = egress.listen().then((port) =>
        jar.setProxy({
          mode: "fixed_servers",
          proxyRules: `http://127.0.0.1:${port}`,
          proxyBypassRules: "<-loopback>",
        }),
      );
      created.network.catch(() => undefined);
      group = created;
      this.groups.set(owner, group);
      this.owners.set(sessionId, owner);
      jar.webRequest.onBeforeRequest((details, callback) => {
        const entry = [...this.entries.values()].find((entry) => entry.view.webContents.id === details.webContentsId);
        const guarded = !!entry?.page && this.guarded.has(entry.page);
        const allowed =
          details.resourceType === "mainFrame"
            ? guarded || details.url === "about:blank" || navigationAllowed(details.url, sites)
            : requestAllowed(
                details.url,
                entry?.view.webContents.getURL() === "about:blank" && entry.openerURL
                  ? entry.openerURL
                  : (entry?.view.webContents.getURL() ?? ""),
              );
        callback({ cancel: !allowed });
      });
    }
    const { jar, sites, egress, network } = group;
    const partition = `paladin-browser-${owner}`;
    const guardedByPlaywright = () => {
      const page = this.entries.get(sessionId)?.page;
      return !!page && this.guarded.has(page);
    };
    jar.setPermissionRequestHandler((_contents, _permission, callback) => callback(false));
    jar.setPermissionCheckHandler(() => false);
    const view = new WebContentsView({
      ...(popupOptions?.webContents ? { webContents: popupOptions.webContents } : {}),
      webPreferences: {
        ...popupOptions?.webPreferences,
        partition,
        sandbox: true,
        contextIsolation: true,
        nodeIntegration: false,
        nodeIntegrationInSubFrames: true,
        preload: path.join(__dirname, "browserPreload.js"),
      },
    });
    const own = view;
    registerBrowserPrompt(own.webContents, () => this.entries.get(sessionId)?.activity);
    const parking = new BrowserWindow({
      show: false,
      width: 1200,
      height: 800,
      webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false },
    });
    const refuse = (url: string) => {
      const entry = this.entries.get(sessionId);
      if (entry) entry.blocked = url;
    };
    own.webContents.setWindowOpenHandler(({ url }) => {
      const ownerGroup = this.groups.get(owner)!;
      if ((url !== "about:blank" && !navigationAllowed(url, sites)) || ownerGroup.ids.length >= 12) {
        refuse(url);
        return { action: "deny" };
      }
      return {
        action: "allow",
        createWindow: (options) => {
          const id = randomUUID();
          this.owners.set(id, owner);
          ownerGroup.ids.push(id);
          const popup = this.ensure(id, options, own.webContents.getURL());
          const visible = !!this.visible && this.owner(this.visible) === owner;
          ownerGroup.active = id;
          popup.view.webContents.once("dom-ready", () => {
            void this.attachPage(popup, id)
              .then(() => {
                if (visible) this.showPage(id);
                this.state({ event: "browser/opened", sessionId: id, url: popup.view.webContents.getURL() });
              })
              .catch((error: unknown) => {
                popup.blocked = error instanceof Error ? error.message : String(error);
              });
          });
          return popup.view.webContents;
        },
      };
    });
    own.webContents.on("will-navigate", (details) => {
      if (!guardedByPlaywright() && !navigationAllowed(details.url, sites)) {
        details.preventDefault();
        refuse(details.url);
      }
    });
    own.webContents.on("will-redirect", (details) => {
      if (!guardedByPlaywright() && !navigationAllowed(details.url, sites)) {
        details.preventDefault();
        refuse(details.url);
      }
    });
    own.webContents.on("did-navigate", (_event, url) => this.state({ event: "browser/navigated", sessionId, url }));
    const restoreAnnotations = () => {
      // A navigation event can arrive before the new document accepts
      // Playwright evaluation. Retry once after its first layout frame.
      void this.renderAnnotations(sessionId).catch(() => undefined);
      setTimeout(() => {
        void this.renderAnnotations(sessionId).catch(() => undefined);
      }, 100);
    };
    own.webContents.on("did-finish-load", restoreAnnotations);
    own.webContents.on("did-navigate-in-page", restoreAnnotations);
    // A detached view cannot receive real CDP pointer clicks. Give each
    // background session a hidden window with a full-size surface instead.
    parking.contentView.addChildView(own);
    own.setBounds({ x: 0, y: 0, width: 1200, height: 800 });
    own.webContents.setBackgroundThrottling(false);
    // WebRTC would otherwise send UDP straight to any address.
    own.webContents.setWebRTCIPHandlingPolicy("disable_non_proxied_udp");
    const entry: Entry = {
      attaching: null,
      popup: popupOptions !== undefined,
      openerURL,
      activity: null,
      contents: own.webContents,
      view: own,
      parking,
      page: null,
      targetId: "",
      url: "",
      attached: false,
      binding: "",
      sites,
      blocked: "",
      egress,
      network,
      routed: [],
      refused: [],
    };
    this.entries.set(sessionId, entry);
    own.webContents.once("destroyed", () => {
      if (this.entries.get(sessionId) !== entry) return;
      const shown = this.visible === sessionId;
      this.dropPage(sessionId);
      if (shown && this.groups.has(owner)) this.showPage(this.active(owner));
    });
    own.webContents.on("page-title-updated", () => this.state({ event: "browser/tabs", sessionId }));
    this.touch(sessionId);
    return entry;
  }

  private attachPage(entry: Entry, id: string): Promise<void> {
    entry.attaching ??= this.attachFresh(entry, id).finally(() => {
      entry.attaching = null;
    });
    return entry.attaching;
  }
  private async attachFresh(entry: Entry, id: string): Promise<void> {
    if (!entry.page) {
      if (!entry.popup && !entry.view.webContents.getURL()) await entry.view.webContents.loadURL("about:blank");
      entry.targetId = await this.hub.register(entry.view.webContents);
      entry.page = await this.findPage(entry.targetId);
      entry.activity = new BrowserPageActivity(entry.page, () =>
        this.state({ event: "browser/dialog", sessionId: id }),
      );
    }
    await this.guardNavigation(entry);
    if (!entry.binding) {
      entry.binding = `__paladinAnnotation_${randomUUID().replace(/-/g, "")}`;
      await entry.page.exposeBinding(entry.binding, (_source, message: unknown) => this.annotationMessage(id, message));
    }
  }

  private connect(): Promise<Browser> {
    if (this.browser?.isConnected()) return Promise.resolve(this.browser);
    if (!this.connecting) {
      this.connecting = this.connectFresh()
        .then((browser) => {
          this.browser = browser;
          return browser;
        })
        .finally(() => {
          this.connecting = null;
        });
    }
    return this.connecting;
  }

  private async connectFresh(): Promise<Browser> {
    const client = createRequire(__filename)(path.join(__dirname, "vendor", "playwright-core")) as PlaywrightCore;
    return client.chromium.connectOverCDP(this.hub.transport());
  }

  private async findPage(targetId: string): Promise<Page> {
    const browser = await this.connect();
    for (let attempt = 0; attempt < 30; attempt++) {
      for (const context of browser.contexts()) {
        for (const page of context.pages()) {
          const cdp = await context.newCDPSession(page);
          try {
            const info = (await cdp.send("Target.getTargetInfo")) as { targetInfo: { targetId: string } };
            if (info.targetInfo.targetId === targetId) return page;
          } finally {
            await cdp.detach();
          }
        }
      }
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    throw new Error("Playwright did not find the local browser page");
  }
}
