import { bridge, hasBridge } from "../../core/bridge";
import { inputEl } from "../../core/dom";
import { state } from "../../core/state";
import { escapeHtml, escapeAttr } from "../../core/format";
import { icon } from "../../icons";
import { errorText } from "./utils";
import type { BrowserTab } from "./types";

export function newBrowserTab(sessionId: string, key: string, onNavigate: () => void, onPass: () => void): BrowserTab {
  const body = document.createElement("div");
  body.className = "pane-browser";
  body.innerHTML = `<div class="browser-pages" role="tablist" aria-label="Agent browser tabs"></div><form class="browser-toolbar"><button type="button" data-browser-action="back" aria-label="Back">←</button><button type="button" data-browser-action="forward" aria-label="Forward">→</button><button type="button" data-browser-action="reload" aria-label="Reload">↻</button><input class="browser-url" type="url" inputmode="url" spellcheck="false" placeholder="http://localhost:8080 or https://…" aria-label="Browser URL" /><button class="browser-open" type="submit">Open</button><button class="browser-annotate" type="button" aria-label="Comment on elements" aria-pressed="false" title="Comment on elements">${icon("comments", "h-4 w-4")}<span>Comment</span></button><button class="browser-pass" type="button" disabled>Pass to agent</button></form><div class="browser-tools"><button type="button" data-browser-control>Take control</button><select aria-label="Browser viewport" class="browser-viewport"><option value="1200,800">Desktop</option><option value="390,844">Mobile</option><option value="768,1024">Tablet</option></select><button type="button" data-browser-diagnostics>Console & network</button></div><div class="browser-dialog" hidden><p></p><input aria-label="Dialog response" /><button type="button" data-browser-dialog="accept">Accept</button><button type="button" data-browser-dialog="dismiss">Dismiss</button></div><div class="browser-diagnostics" role="log" aria-label="Browser diagnostics" hidden></div><p class="browser-status" role="status">Open a local app or website in the agent browser, separate from your personal browser.</p><div class="browser-surface" aria-label="Browser page"></div>`;
  const tab: BrowserTab = {
    kind: "browser",
    key,
    sessionId,
    title: "Agent browser",
    body,
    url: "",
    picking: false,
    pickToken: 0,
    noteCount: 0,
    passing: false,
  };
  body.querySelector<HTMLFormElement>("form")!.addEventListener("submit", (event) => {
    event.preventDefault();
    const url = body.querySelector<HTMLInputElement>(".browser-url")!.value.trim();
    navigateBrowser(tab, url, onNavigate);
  });
  body.querySelector<HTMLButtonElement>(".browser-annotate")!.addEventListener("click", () => {
    if (tab.picking) stopBrowserPick(tab);
    else void startBrowserPick(tab);
  });
  body
    .querySelector<HTMLButtonElement>(".browser-pass")!
    .addEventListener("click", () => void passBrowserComments(tab, onPass));
  body.addEventListener("click", (event) => {
    const button = (event.target as HTMLElement).closest<HTMLButtonElement>("button");
    if (!button) return;
    if (button.dataset.browserDialog)
      void browserAction(tab, {
        action: "dialog",
        accept: button.dataset.browserDialog === "accept",
        text: body.querySelector<HTMLInputElement>(".browser-dialog input")!.value,
      });
    if (button.dataset.browserAction)
      void browserAction(tab, { action: button.dataset.browserAction, tabId: button.dataset.browserTab });
    if (button.hasAttribute("data-browser-control"))
      void bridge()
        .browser?.control?.(sessionId, tab.control === "user" ? "agent" : "user")
        .catch((error: unknown) => {
          body.querySelector(".browser-status")!.textContent = errorText(error);
        });
    if (button.hasAttribute("data-browser-new")) {
      const url = body.querySelector<HTMLInputElement>(".browser-url")!.value.trim();
      if (url) void browserAction(tab, { action: "new_tab", url });
      else body.querySelector(".browser-status")!.textContent = "Enter a URL, then add a tab.";
    }
    if (button.hasAttribute("data-browser-diagnostics"))
      void browserAction(tab, { action: "diagnostics" }).then((result) => {
        const panel = body.querySelector<HTMLElement>(".browser-diagnostics")!;
        panel.hidden = !panel.hidden;
        renderDiagnostics(panel, result);
        onNavigate();
      });
  });
  body.querySelector<HTMLSelectElement>(".browser-viewport")!.addEventListener("change", (event) => {
    const [width, height] = (event.target as HTMLSelectElement).value.split(",").map(Number);
    void browserAction(tab, { action: "viewport", width, height, mobile: width < 500 });
  });
  updateBrowserToolbar(tab);
  return tab;
}

function renderDiagnostics(panel: HTMLElement, result: unknown): void {
  panel.replaceChildren();
  const data = result && typeof result === "object" ? (result as Record<string, unknown>) : {};
  for (const [key, title] of [
    ["console", "Console"],
    ["network", "Network"],
  ]) {
    const rows = Array.isArray(data[key]) ? (data[key] as unknown[]) : [];
    const heading = document.createElement("h4");
    heading.textContent = `${title} · ${rows.length}`;
    panel.append(heading);
    if (!rows.length) {
      const empty = document.createElement("p");
      empty.className = "browser-diagnostic-empty";
      empty.textContent = "No activity recorded.";
      panel.append(empty);
    }
    for (const raw of rows) {
      if (!raw || typeof raw !== "object") continue;
      const item = raw as Record<string, unknown>;
      const row = document.createElement("div");
      row.className = "browser-diagnostic-row";
      const type = document.createElement("span");
      type.textContent = String(item.type ?? "log");
      const message = document.createElement("span");
      message.textContent = String(item.text ?? "");
      row.append(type, message);
      panel.append(row);
    }
  }
}

async function browserAction(tab: BrowserTab, args: Record<string, unknown>): Promise<unknown> {
  try {
    const api = bridge().browser?.action;
    if (!api) throw new Error("Browser controls need the current desktop build.");
    return await api(tab.sessionId, args);
  } catch (error) {
    tab.body.querySelector(".browser-status")!.textContent = errorText(error);
    return null;
  }
}

export function stopBrowserPick(tab: BrowserTab): void {
  if (!tab.picking) return;
  tab.picking = false;
  tab.pickToken++;
  void bridge()
    .browser?.cancelPick(tab.sessionId)
    .catch((error: unknown) => {
      tab.body.querySelector<HTMLElement>(".browser-status")!.textContent = errorText(error);
    });
  updateBrowserToolbar(tab);
}

async function startBrowserPick(tab: BrowserTab): Promise<void> {
  if (!hasBridge() || !bridge().browser?.pick) {
    tab.body.querySelector<HTMLElement>(".browser-status")!.textContent =
      "Element selection needs the desktop browser.";
    return;
  }
  tab.picking = true;
  const token = ++tab.pickToken;
  updateBrowserToolbar(tab);
  try {
    await bridge().browser!.cancelPick(tab.sessionId);
  } catch (error) {
    if (token === tab.pickToken) {
      tab.picking = false;
      tab.body.querySelector<HTMLElement>(".browser-status")!.textContent = errorText(error);
      updateBrowserToolbar(tab);
    }
    return;
  }
  if (!tab.picking || token !== tab.pickToken) return;
  while (tab.picking && token === tab.pickToken) {
    try {
      const element = await bridge().browser!.pick(tab.sessionId);
      if (!tab.picking || token !== tab.pickToken || !element) break;
    } catch (error) {
      if (token === tab.pickToken)
        tab.body.querySelector<HTMLElement>(".browser-status")!.textContent = errorText(error);
      break;
    }
  }
  if (token === tab.pickToken) {
    tab.picking = false;
    updateBrowserToolbar(tab);
  }
}

export function updateBrowserToolbar(tab: BrowserTab): void {
  const dialog = tab.body.querySelector<HTMLElement>(".browser-dialog")!;
  dialog.hidden = !tab.dialog;
  if (tab.dialog) {
    dialog.querySelector("p")!.textContent = `${tab.dialog.type}: ${tab.dialog.message}`;
    const input = dialog.querySelector("input")!;
    if (document.activeElement !== input) input.value = tab.dialog.defaultValue;
    input.hidden = tab.dialog.type !== "prompt";
  }
  const pages = tab.body.querySelector<HTMLElement>(".browser-pages")!;
  const html =
    (tab.pages ?? [])
      .map(
        (page) =>
          `<span class="browser-page"><button type="button" role="tab" aria-selected="${page.active}" data-browser-action="switch_tab" data-browser-tab="${escapeAttr(page.id)}" title="${escapeAttr(page.url)}">${escapeHtml(page.title)}</button><button type="button" data-browser-action="close_tab" data-browser-tab="${escapeAttr(page.id)}" aria-label="Close ${escapeAttr(page.title)}">×</button></span>`,
      )
      .join("") + '<button type="button" data-browser-new aria-label="Add browser tab">+</button>';
  if (pages.innerHTML !== html) pages.innerHTML = html;
  const control = tab.body.querySelector<HTMLButtonElement>("[data-browser-control]")!;
  control.textContent = tab.control === "user" ? "Return to agent" : "Take control";
  control.setAttribute("aria-pressed", String(tab.control === "user"));
  const toggle = tab.body.querySelector<HTMLButtonElement>(".browser-annotate")!;
  toggle.setAttribute("aria-pressed", String(tab.picking));
  toggle.title = tab.picking ? "Stop selecting elements" : "Comment on elements";
  const pass = tab.body.querySelector<HTMLButtonElement>(".browser-pass")!;
  pass.disabled = tab.passing || tab.noteCount === 0;
  pass.textContent = tab.noteCount ? `Pass to agent (${tab.noteCount})` : "Pass to agent";
}

async function passBrowserComments(tab: BrowserTab, onPass: () => void): Promise<void> {
  if (tab.passing || !hasBridge() || !bridge().browser?.getNotes) return;
  tab.passing = true;
  updateBrowserToolbar(tab);
  stopBrowserPick(tab);
  try {
    const notes = await bridge().browser!.getNotes(tab.sessionId);
    if (!notes.length || state.sessionId !== tab.sessionId) return;
    const lines = notes.map(
      (note, index) =>
        `${index + 1}. URL: ${note.url}\n   Element: <${note.tag}>${note.label || note.text ? ` ${JSON.stringify(note.label || note.text)}` : ""}\n   CSS selector: ${note.selector}\n   Change: ${note.comment}`,
    );
    const feedback = `Browser UI feedback:\n${lines.join("\n")}`;
    inputEl.value = `${inputEl.value.trimEnd()}${inputEl.value.trim() ? "\n\n" : ""}${feedback}`;
    inputEl.dispatchEvent(new Event("input", { bubbles: true }));
    await bridge().browser!.clearNotes(tab.sessionId);
    onPass();
    // The comments went into the composer, so the composer has to be on
    // screen: leaving Browser mode is part of "pass to agent".
    window.dispatchEvent(new Event("paladin:pass-to-agent"));
    inputEl.focus();
  } catch (error) {
    tab.body.querySelector<HTMLElement>(".browser-status")!.textContent = errorText(error);
  } finally {
    tab.passing = false;
    updateBrowserToolbar(tab);
  }
}

export function navigateBrowser(tab: BrowserTab, url: string, onNavigate: () => void): void {
  stopBrowserPick(tab);
  const status = tab.body.querySelector<HTMLElement>(".browser-status")!;
  if (!url) {
    status.textContent = "Enter a URL.";
    return;
  }
  tab.body.querySelector<HTMLInputElement>(".browser-url")!.value = url;
  if (!hasBridge() || !bridge().browser) {
    status.textContent = "The desktop browser is unavailable.";
    return;
  }
  status.textContent = "Opening…";
  void bridge()
    .browser!.open(tab.sessionId, url)
    .then(
      () => {
        tab.url = url;
        status.textContent = url;
        onNavigate();
      },
      (error: unknown) => {
        status.textContent = errorText(error);
      },
    );
}
