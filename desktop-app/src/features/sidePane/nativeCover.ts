// What can sit over a native page, and the still image shown in its place.
// These read and write the DOM only; the pane decides when to freeze a page.

export function modalCoveringPage(surface: HTMLElement | null): boolean {
  const explorer = document.querySelector<HTMLElement>(".ide-explorer");
  if (explorer && getComputedStyle(explorer).visibility !== "hidden") {
    // The explorer stays open until its button is pressed, so it is often on
    // screen beside the page, as a column of the IDE. Only a drawer that
    // floats over the page (or one whose page cannot be measured) hides it.
    if (!surface) return true;
    const a = explorer.getBoundingClientRect();
    const b = surface.getBoundingClientRect();
    if (a.left < b.right - 1 && a.right > b.left + 1 && a.top < b.bottom - 1 && a.bottom > b.top + 1) return true;
  }
  return ["settingsModal", "sessionModal", "confirmModal", "siteModal", "askModal"].some((id) => {
    const el = document.getElementById(id);
    return el && !el.classList.contains("hidden");
  });
}

// A bare sample grid over the surface finds any overlay without a list of
// them: whatever answers a hit test there that is not the surface itself
// is on top of it.
const COVER_COLS = 7;
const COVER_ROWS = 5;
// The live view needs a moment to paint after it is re-attached; keeping
// the still this long avoids a blank flash.
const STILL_RELEASE_MS = 180;

export function overlayOver(surface: HTMLElement): boolean {
  const r = surface.getBoundingClientRect();
  if (r.width < 1 || r.height < 1) return false;
  // The toast ignores the pointer, so a hit test cannot see it.
  const toast = document.getElementById("toast");
  if (toast && !toast.classList.contains("hidden")) {
    const t = toast.getBoundingClientRect();
    if (t.left < r.right && t.right > r.left && t.top < r.bottom && t.bottom > r.top) return true;
  }
  for (let col = 0; col < COVER_COLS; col++) {
    for (let row = 0; row < COVER_ROWS; row++) {
      const hit = document.elementFromPoint(
        r.left + ((col + 0.5) / COVER_COLS) * r.width,
        r.top + ((row + 0.5) / COVER_ROWS) * r.height,
      );
      if (hit && !surface.contains(hit)) return true;
    }
  }
  return false;
}

export function showStill(surface: HTMLElement, data: string): void {
  surface.style.backgroundImage = `url("${data}")`;
  surface.style.backgroundSize = "100% 100%";
  surface.style.backgroundRepeat = "no-repeat";
}

function clearStill(surface: HTMLElement): void {
  surface.style.backgroundImage = "";
  surface.style.backgroundSize = "";
  surface.style.backgroundRepeat = "";
}

// clearStillSoon drops the still after the live view has had time to paint.
export function clearStillSoon(surface: HTMLElement): void {
  window.setTimeout(() => clearStill(surface), STILL_RELEASE_MS);
}
