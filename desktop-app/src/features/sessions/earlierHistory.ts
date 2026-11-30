import * as api from "../../core/api";
import { chatViewEl, messagesEl } from "../../core/dom";
import { state } from "../../core/state";
import type { HistoryPage, MessageInfo } from "../../core/types";
import { toast } from "../../ui/toast";
import { renderGreeting, scrollToBottom, setJumpStartBusy, setMoreAbove, unpinFollow } from "../chatView";
import { prependRows } from "../prependRows";
import { refreshChanges } from "../sidePane";
import { buildHistory } from "./history";

// createEarlierHistory owns how a persisted transcript is paged into the chat:
// the newest page paints at once and older turns load as the reader climbs.
// `currentGeneration` is the session-open counter; work that finishes for an
// older open is discarded.
export function createEarlierHistory(currentGeneration: () => number) {
  // HISTORY_PAGE is how many transcript rows are painted at once. Long
  // sessions used to fetch, parse and build every message before the
  // first pixels; older rows now load on demand. The core turn-aligns
  // every window, so each page is a whole number of turn groups.
  const HISTORY_PAGE = 120;
  let historyStart = 0;
  let historyHasMore = false;
  let historyLoading = false;
  // The one request for an older page that is in flight, so every caller waits
  // on it instead of starting another, and the one older-turn paint at a time.
  let earlierFetch: Promise<void> | null = null;
  let paintingEarlier = false;
  let prefetchedHistory: { sessionId: string; before: number; page: Promise<HistoryPage> } | null = null;
  // Turn groups fetched but not yet painted. Scroll-to-top pops one group
  // per hit, so climbing into deep history happens one question at a time
  // instead of 120 rows at a jump. The queue is newest-first: the group
  // nearest the painted top is shifted from the head.
  let earlierGroups: MessageInfo[][] = [];

  // splitTurnGroups cuts a page into whole turn groups, the same way
  // buildHistory groups rows: a user row opens a new group. The page is
  // turn-aligned already (see the core's HistoryPageStats), so every
  // group here is complete.
  function splitTurnGroups(messages: MessageInfo[]): MessageInfo[][] {
    const groups: MessageInfo[][] = [];
    let current: MessageInfo[] = [];
    for (const message of messages) {
      if (message.role === "user" && current.length) {
        groups.push(current);
        current = [];
      }
      current.push(message);
    }
    if (current.length) groups.push(current);
    return groups;
  }

  function prefetchEarlierHistory(sessionId: string): void {
    if (!historyHasMore || !sessionId) {
      prefetchedHistory = null;
      return;
    }
    const before = historyStart;
    const page = api.sessionHistoryPage(sessionId, state.cwd || null, HISTORY_PAGE, before);
    // Handle a failed speculative request; a click can retry it normally.
    void page.catch(() => {
      if (prefetchedHistory?.page === page) prefetchedHistory = null;
    });
    prefetchedHistory = { sessionId, before, page };
  }

  async function loadHistory(id: string): Promise<void> {
    const generation = currentGeneration();
    const cwd = state.cwd || null;
    const page = await api.sessionHistoryPage(id, cwd, HISTORY_PAGE, 0);
    if (generation === currentGeneration() && id === state.sessionId) renderHistory(page);
  }

  // earlierRow is the hairline at the top of the transcript. Loading is
  // automatic on scroll, so it is not a button any more: it says how much
  // older history remains, and a click still loads the next turn for the
  // rare case scrolling is impossible (a zero-height view, for instance).
  function earlierRow(): HTMLElement {
    const wrap = document.createElement("div");
    wrap.className = "history-earlier";
    wrap.textContent = "";
    wrap.addEventListener("click", () => void loadEarlierTurn());
    return wrap;
  }

  function paintEarlierRow(): void {
    const wrap = messagesEl.querySelector<HTMLElement>(".history-earlier");
    if (!wrap) return;
    const left = earlierGroups.length;
    if (historyLoading) wrap.textContent = "Loading…";
    else if (historyHasMore)
      wrap.textContent = `${left ? `${left} turn${left === 1 ? "" : "s"} ready · ` : ""}scroll for earlier messages`;
    else wrap.textContent = "";
  }

  // syncMoreAbove tells the chat view whether older history is still unpainted
  // (pages not fetched, or turns fetched and waiting), for the Jump to start
  // button.
  function syncMoreAbove(): void {
    setMoreAbove(historyHasMore || earlierGroups.length > 0);
  }

  // fetchEarlierPage brings in the next page of older rows and parks its
  // turn groups in the queue. Row ordinals count from the start of the
  // session, so a turn landing at the end meanwhile does not shift what
  // `historyStart` points at. Callers share one request: asking again while
  // one is in flight waits for it.
  function fetchEarlierPage(): Promise<void> {
    if (earlierFetch) return earlierFetch;
    const id = state.sessionId;
    if (!id || !historyHasMore || earlierGroups.length) return Promise.resolve();
    const generation = currentGeneration();
    const run: Promise<void> = (async () => {
      historyLoading = true;
      paintEarlierRow();
      const cwd = state.cwd || null;
      const before = historyStart;
      try {
        const cached = prefetchedHistory;
        let page: HistoryPage;
        if (cached?.sessionId === id && cached.before === before) {
          page = await cached.page.catch(() => api.sessionHistoryPage(id, cwd, HISTORY_PAGE, before));
        } else {
          page = await api.sessionHistoryPage(id, cwd, HISTORY_PAGE, before);
        }
        if (generation !== currentGeneration() || id !== state.sessionId) return;
        // Groups nearest the painted top must prepend first, so the queue
        // is newest-first and each hit shifts the head.
        earlierGroups = splitTurnGroups(page.messages).reverse();
        historyStart = page.start;
        historyHasMore = page.hasMore;
        if (!page.hasMore) messagesEl.querySelector(".history-earlier")?.remove();
        syncMoreAbove();
        prefetchEarlierHistory(id);
      } catch (error) {
        if (generation === currentGeneration() && id === state.sessionId) {
          toast(`Could not load earlier messages: ${String(error)}`, "error");
        }
      } finally {
        if (generation === currentGeneration()) {
          historyLoading = false;
          paintEarlierRow();
        }
      }
    })().finally(() => {
      if (earlierFetch === run) earlierFetch = null;
    });
    earlierFetch = run;
    return run;
  }

  // olderRowsMount is where older rows go: right under the "earlier" hairline,
  // above every row painted so far (or at the very top once the hairline is
  // gone). Never before the hairline and never at the end: the first made
  // each older turn land under the one before it, and the second dropped the
  // oldest turns below the newest message.
  function olderRowsMount(): ChildNode | null {
    const hairline = messagesEl.querySelector(":scope > .history-earlier");
    return hairline ? hairline.nextSibling : messagesEl.firstChild;
  }

  // loadEarlierTurn prepends exactly one whole turn group, the one just above
  // the painted top, and fetches the next page when the queue runs dry. One
  // paint runs at a time, so a burst of scroll events cannot stack several.
  async function loadEarlierTurn(): Promise<void> {
    if (!state.sessionId || paintingEarlier) return;
    paintingEarlier = true;
    const generation = currentGeneration();
    try {
      if (!earlierGroups.length) {
        if (!historyHasMore) return;
        await fetchEarlierPage();
      }
      const group = earlierGroups.shift();
      if (generation !== currentGeneration() || !group) return;
      const holder = document.createElement("div");
      buildHistory(holder, group, !state.subagent);
      const fragment = document.createDocumentFragment();
      while (holder.firstChild) fragment.append(holder.firstChild);
      prependRows(chatViewEl, messagesEl, fragment, olderRowsMount());
      paintEarlierRow();
      syncMoreAbove();
      // Warm the next page while the user reads this one.
      if (!earlierGroups.length && historyHasMore) void fetchEarlierPage();
    } finally {
      paintingEarlier = false;
    }
    // Short turns can leave the reader still near the top.
    requestAnimationFrame(loadEarlierIfNear);
  }

  // NEAR_TOP_MIN_PX is the smallest distance from the top at which the next
  // older turn starts loading: one screen, so it is painted before the reader
  // gets there instead of stopping them at a hard top.
  const NEAR_TOP_MIN_PX = 400;

  function loadEarlierIfNear(): void {
    if (chatViewEl.clientHeight === 0) return;
    if (chatViewEl.scrollTop > Math.max(NEAR_TOP_MIN_PX, chatViewEl.clientHeight)) return;
    if (historyHasMore || earlierGroups.length) void loadEarlierTurn();
  }

  // jumpToStart loads every older turn, then puts the reader on the first
  // message. The turns are built off screen, a frame at a time so the app stays
  // responsive, and inserted in one go.
  async function jumpToStart(): Promise<void> {
    const id = state.sessionId;
    if (!id || paintingEarlier) return;
    paintingEarlier = true;
    const generation = currentGeneration();
    const live = (): boolean => generation === currentGeneration() && id === state.sessionId;
    setJumpStartBusy(true);
    unpinFollow();
    try {
      const groups: MessageInfo[][] = [];
      for (;;) {
        groups.push(...earlierGroups.splice(0));
        if (!historyHasMore) break;
        await fetchEarlierPage();
        if (!live()) return;
        if (!earlierGroups.length) break;
      }
      const fragment = document.createDocumentFragment();
      let sliceStart = performance.now();
      for (const group of groups.reverse()) {
        const holder = document.createElement("div");
        buildHistory(holder, group, !state.subagent);
        while (holder.firstChild) fragment.append(holder.firstChild);
        if (performance.now() - sliceStart > 12) {
          await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
          if (!live()) return;
          sliceStart = performance.now();
        }
      }
      messagesEl.insertBefore(fragment, olderRowsMount());
      paintEarlierRow();
      syncMoreAbove();
      chatViewEl.scrollTop = 0;
    } finally {
      paintingEarlier = false;
      setJumpStartBusy(false);
    }
  }

  // renderHistory paints a persisted transcript page. An older core may
  // still answer with a bare array; accept both shapes.
  function renderHistory(raw: HistoryPage | MessageInfo[]): void {
    const page: HistoryPage = Array.isArray(raw) ? { messages: raw, start: 0, hasMore: false, total: raw.length } : raw;
    historyStart = page.start ?? 0;
    historyHasMore = page.hasMore === true;
    historyLoading = false;
    earlierFetch = null;
    paintingEarlier = false;
    prefetchedHistory = null;
    earlierGroups = [];
    syncMoreAbove();
    setJumpStartBusy(false);
    messagesEl.innerHTML = "";
    // One layout for the whole transcript: keep the container display:none
    // while rows are appended, then paint once.
    messagesEl.style.display = "none";
    if (historyHasMore) {
      messagesEl.append(earlierRow());
      paintEarlierRow();
    }
    // A subagent's conversation is driven by its parent: no rewinding it.
    buildHistory(messagesEl, page.messages ?? [], !state.subagent);
    void refreshChanges(state.sessionId);
    messagesEl.style.display = "";

    if (messagesEl.childElementCount === 0) {
      renderGreeting();
    }

    scrollToBottom();
    prefetchEarlierHistory(state.sessionId);
    // A page shorter than the screen has nothing above to scroll to: keep
    // filling it in.
    requestAnimationFrame(loadEarlierIfNear);
  }

  // reset forgets paging for a conversation that is going away.
  function reset(): void {
    historyHasMore = false;
    earlierGroups = [];
    earlierFetch = null;
    syncMoreAbove();
  }

  return { loadHistory, renderHistory, loadEarlierIfNear, jumpToStart, reset };
}
