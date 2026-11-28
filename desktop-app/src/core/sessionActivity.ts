// Status is keyed independently of the session catalog. Consumers subscribe
// to the sessions they display; one busy session never repaints every row.
const listeners = new Map<string, Set<() => void>>();
const dirty = new Set<string>();
let timer = 0;

export function onSessionActivity(sessionId: string, listener: () => void): () => void {
  let set = listeners.get(sessionId);
  if (!set) {
    set = new Set();
    listeners.set(sessionId, set);
  }
  set.add(listener);
  return () => {
    set.delete(listener);
    if (!set.size) listeners.delete(sessionId);
  };
}

export function sessionActivityChanged(sessionId: string): void {
  dirty.add(sessionId);
  if (timer) return;
  timer = window.setTimeout(() => {
    timer = 0;
    const ids = [...dirty];
    dirty.clear();
    const callbacks = new Set<() => void>();
    for (const id of ids) for (const callback of listeners.get(id) ?? []) callbacks.add(callback);
    for (const callback of callbacks) callback();
    window.dispatchEvent(new CustomEvent("paladin:session-activity", { detail: ids }));
  }, 100);
}
