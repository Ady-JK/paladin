import * as api from "../../core/api";
import { escapeAttr, escapeHtml } from "../../core/format";
import { state } from "../../core/state";
import { icon } from "../../icons";
import { errorText } from "./utils";

// The pane's history menu: which saved side chats this conversation has. The
// pane decides what opening or deleting one does to its tabs; this module owns
// how the list is loaded and drawn.
export type SavedChatsMenu = { menu: HTMLElement; button: HTMLButtonElement; items: HTMLElement };

const NO_SAVED_CHATS = `<p class="pane-menu-note">No saved side chats.</p>`;

export function closeSavedChats({ menu, button }: SavedChatsMenu): void {
  menu.hidden = true;
  button.setAttribute("aria-expanded", "false");
}

function ago(ms: number): string {
  const min = Math.round((Date.now() - ms) / 60000);
  if (min < 1) return "just now";
  if (min < 60) return `${min}m ago`;
  const h = Math.round(min / 60);
  return h < 24 ? `${h}h ago` : `${Math.round(h / 24)}d ago`;
}

export async function openSavedChats({ menu, button, items }: SavedChatsMenu): Promise<void> {
  const sessionId = state.sessionId;
  menu.hidden = false;
  button.setAttribute("aria-expanded", "true");
  if (!sessionId) {
    items.innerHTML = `<p class="pane-menu-note">No conversation yet.</p>`;
    return;
  }
  items.innerHTML = `<p class="pane-menu-note">Loading…</p>`;
  try {
    const chats = (await api.listSideChats(sessionId, state.cwd || null)) ?? [];
    // The answer is for the chat that was open when the menu was asked for.
    if (state.sessionId !== sessionId || menu.hidden) return;
    items.innerHTML = chats.length
      ? `<p class="pane-menu-label">Saved side chats</p>` +
        chats
          .map(
            (c) =>
              `<div class="pane-hist-item" data-chat="${escapeAttr(c.id)}">` +
              `<button type="button" role="menuitem" class="pane-hist-open"><span class="truncate">${escapeHtml(c.title || "Side chat")}</span>` +
              `<span class="pane-hist-meta">${ago(c.updatedAt)} · ${c.messageCount} messages</span></button>` +
              `<button type="button" class="pane-hist-del" title="Delete" aria-label="Delete ${escapeAttr(c.title || "side chat")}">${icon("trash", "h-3 w-3")}</button>` +
              `</div>`,
          )
          .join("")
      : NO_SAVED_CHATS;
  } catch (error) {
    items.innerHTML = `<p class="pane-menu-note side-error">${escapeHtml(errorText(error))}</p>`;
  }
}

// removeSavedChatRow drops one deleted chat from the open list, and says so
// when it was the last.
export function removeSavedChatRow({ items }: SavedChatsMenu, row: HTMLElement): void {
  row.remove();
  if (!items.querySelector(".pane-hist-item")) items.innerHTML = NO_SAVED_CHATS;
}
