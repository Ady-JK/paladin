// window.ts owns the desktop shell chrome: theme, sidebar, window buttons.

import { $, agentTabEl, paintIcons, sidebarEl } from "../core/dom";
import * as api from "../core/api";
import { state } from "../core/state";
import { bridge, hasBridge } from "../core/bridge";
import { icon } from "../icons";

export type ColorMode = "system" | "light" | "dark";
const colorKey = "paladin.colorMode";
const colorModes: ColorMode[] = ["system", "light", "dark"];
const systemDark = window.matchMedia("(prefers-color-scheme: dark)");
let colorMode: ColorMode = colorModes.includes(localStorage.getItem(colorKey) as ColorMode)
  ? (localStorage.getItem(colorKey) as ColorMode)
  : "dark";

export function getColorMode(): ColorMode {
  return colorMode;
}
export function setColorMode(mode: ColorMode): void {
  colorMode = mode;
  localStorage.setItem(colorKey, mode);
  state.dark = mode === "system" ? systemDark.matches : mode === "dark";
  applyShellTheme();
  paintIcons();
}

// applyShellTheme updates the renderer and the native guest surfaces. The
// guest pages paint their own content, but until they commit the view
// background is what the user sees, so it must follow the shell.
function applyShellTheme(): void {
  document.documentElement.classList.toggle("dark", state.dark);
  document.documentElement.classList.toggle("light", !state.dark);
  if (hasBridge()) {
    api.setExternalTheme(state.dark).catch(() => undefined);
  }
}

function toggleTheme(): void {
  setColorMode(state.dark ? "light" : "dark");
}

// toggleThemeFromKey flips the shell theme from a keyboard shortcut.
export function toggleThemeFromKey(): void {
  toggleTheme();
}

// toggleSidebarFromKey is the Sessions-button toggle without the
// pointer, so a shortcut can hide or show the sessions drawer.
export function toggleSidebarFromKey(): void {
  if (state.collapsed) openSessions();
  else closeSessions();
}

// paintSideVisibility shows the sessions column. It is a real column in
// the shell's flex row, so opening it narrows the main card instead of
// covering it; the card animates its width with the panel rather than
// reflowing the page under a floating overlay.
function paintSideVisibility(): void {
  const open = !state.collapsed;
  sidebarEl.classList.toggle("is-closed", !open);
  sidebarEl.inert = !open;
  agentTabEl.setAttribute("aria-expanded", String(open));
  // It is a toggle, not a "you are here" tab. Marking it aria-selected
  // unconditionally told every screen reader (and any [aria-selected] style)
  // that Sessions was the current view in every mode — the highlight that
  // looked stuck on the rail.
  agentTabEl.removeAttribute("aria-selected");
  agentTabEl.setAttribute("aria-label", "Sessions");
  agentTabEl.title = open ? "Hide sessions" : "Show sessions";
}

// The sessions column is a panel the user opens and closes, and only the
// user: its rail button (or the shortcut) is the one way out. Nothing else
// dismisses it behind their back, not a click on the conversation, not Escape,
// not another panel opening, not a change between Agent and IDE mode. A panel
// that vanishes because something else happened is a surprise, and it also
// resizes the conversation and makes selecting text or dragging a file out of
// it impossible. The file explorer follows the same rule, and the two can be
// open side by side.
function openSessions(): void {
  if (!state.collapsed) return;
  state.collapsed = false;
  paintSideVisibility();
  window.dispatchEvent(new Event("paladin:sessions-drawer-opened"));
}

function closeSessions(): void {
  if (state.collapsed) return;
  state.collapsed = true;
  paintSideVisibility();
}

function wireDrawer(): void {
  sidebarEl.addEventListener("click", (event) => {
    const target = event.target as HTMLElement;
    if (target.closest("[data-row-menu], [data-fold], input.session-rename")) return;
    // Picking a session keeps the column open: it is where the list of
    // sessions lives, and closing it after every pick makes browsing
    // several conversations a reopen-every-time job.
    if (target.closest("#newSessionBtn")) {
      window.dispatchEvent(new Event("paladin:ide-show-agent"));
    }
  });
  agentTabEl.addEventListener("click", toggleSidebarFromKey);
  // A mode change repaints the column but never opens or closes it.
  window.addEventListener("paladin:ide-mode-changed", paintSideVisibility);
}

async function setupWindow(): Promise<void> {
  // Outside Electron (the dev server opened in a plain browser) there are no
  // window operations to wire, but the controls must still be inert-looking
  // rather than dead: mark them so a click says why instead of doing nothing.
  if (!hasBridge()) {
    for (const id of ["#windowMinimizeBtn", "#windowMaximizeBtn", "#windowCloseBtn"]) {
      const button = document.querySelector<HTMLButtonElement>(id);
      if (!button) continue;
      button.disabled = true;
      button.title = `${button.title} (desktop only)`;
    }
    return;
  }

  const windows = bridge().windows;

  const run = (action: Promise<unknown>): void => {
    action.catch((error) => console.error("window:", error));
  };

  $("#windowMinimizeBtn").addEventListener("click", () => {
    run(windows.minimize());
  });

  $("#windowMaximizeBtn").addEventListener("click", () => {
    run(windows.toggleMaximize());
  });

  $("#windowCloseBtn").addEventListener("click", () => {
    run(windows.close());
  });

  const paintMaximizeIcon = async (): Promise<void> => {
    const holder = document.querySelector<HTMLElement>("#windowMaximizeBtn [data-icon]");
    if (!holder) {
      return;
    }

    const maximized = await windows.isMaximized();
    holder.innerHTML = icon(maximized ? "window-restore" : "window-maximize", "h-3 w-3");
  };

  await paintMaximizeIcon().catch(() => undefined);
  windows.onResized(() => {
    void paintMaximizeIcon().catch(() => undefined);
  });

  const titleBar = $("#titleBar");

  // The header is a drag region now (frameless window). Double-clicking
  // any non-button part still toggles maximize where the compositor
  // forwards the event; the maximize button covers the rest.
  titleBar.addEventListener("dblclick", (event) => {
    if ((event.target as HTMLElement).closest("button")) {
      return;
    }
    run(windows.toggleMaximize());
  });
}

// initWindow wires the shell controls and sets up the native window.
export function initWindow(): void {
  setColorMode(colorMode);
  systemDark.addEventListener("change", () => {
    if (colorMode === "system") setColorMode("system");
  });
  $("#themeToggleBtn").addEventListener("click", toggleTheme);
  wireDrawer();
  paintSideVisibility();

  void setupWindow();
}
