// Native pages follow their surface while it moves.
//
// Electron positions a WebContentsView by integer pixel bounds in another
// process, and a view cannot be clipped to a rounded, sliding panel: it does
// not inherit a CSS transition. Without help, the 200ms a panel spends
// opening or closing leaves the page pinned at its old rectangle, sticking
// out past the panel it belongs to and painting over its neighbours. So
// while the surface is moving, its bounds are sent once per frame. Nothing
// is sent for a frame that did not move, and the loop stops a while after
// the rectangle settles.
let followFrame = 0;
let followSurfaceEl: HTMLElement | null = null;
let followApply: ((bounds: PageBounds) => void) | null = null;

export type PageBounds = { x: number; y: number; width: number; height: number };

// A transition starts slow, so the first frames of an ease can look still.
// Counting a run of identical frames — not just two — is what tells "the
// panel is easing out of its rest pose" apart from "it has finished".
const FOLLOW_SETTLE_FRAMES = 10;
// However slow a panel is, the loop gives up after this, so a stuck value
// can never leave a frame loop running for the life of the window.
const FOLLOW_MAX_MS = 1500;

export function stopFollow(): void {
  if (followFrame) cancelAnimationFrame(followFrame);
  followFrame = 0;
  followSurfaceEl = null;
  followApply = null;
}

// isFollowing reports whether the frame loop is running.
export function isFollowing(): boolean {
  return followFrame !== 0;
}

export function followNative(surface: HTMLElement, apply: (bounds: PageBounds) => void): void {
  followSurfaceEl = surface;
  followApply = apply;
  if (followFrame) return;
  let last: PageBounds | null = null;
  let steady = 0;
  const startedAt = performance.now();
  const step = (): void => {
    followFrame = requestAnimationFrame(step);
    const el = followSurfaceEl;
    const send = followApply;
    if (!el || !send || !el.isConnected || performance.now() - startedAt > FOLLOW_MAX_MS) {
      stopFollow();
      return;
    }
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) {
      stopFollow();
      return;
    }
    const next = { x: r.left, y: r.top, width: r.width, height: r.height };
    const moved =
      !last ||
      Math.abs(next.x - last.x) > 0.5 ||
      Math.abs(next.y - last.y) > 0.5 ||
      Math.abs(next.width - last.width) > 0.5 ||
      Math.abs(next.height - last.height) > 0.5;
    if (!moved) {
      if (++steady > FOLLOW_SETTLE_FRAMES) stopFollow();
      return;
    }
    steady = 0;
    last = next;
    send(next);
  };
  followFrame = requestAnimationFrame(step);
}
