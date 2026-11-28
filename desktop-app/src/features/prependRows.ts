// prependRows.ts inserts older rows above the ones already painted without
// moving what the reader is looking at.
//
// Rows are laid out lazily (`content-visibility: auto`): until a row has been
// on screen it counts for a 120px placeholder, however tall it really is. A
// group of older rows prepended that way grew the transcript by a guess, the
// scroll position was set from the guess, and the real heights arrived a frame
// later, thousands of pixels away from where the reader was. So the new rows
// are made to lay out for real once, their true heights are remembered as
// their placeholder size, and the reader's own row is then pinned in place.

export function prependRows(view: HTMLElement, parent: HTMLElement, rows: DocumentFragment, before: Node | null): void {
  const lazy = Array.from(rows.children).filter((el): el is HTMLElement => el.classList.contains("turn-row"));
  const anchor = firstVisibleFrom(view, before);
  const anchorTop = anchor?.getBoundingClientRect().top ?? 0;

  parent.insertBefore(rows, before);

  for (const row of lazy) row.style.contentVisibility = "visible";
  const heights = lazy.map((row) => row.getBoundingClientRect().height);
  lazy.forEach((row, i) => {
    row.style.containIntrinsicSize = `auto ${heights[i]}px`;
    row.style.contentVisibility = "";
  });

  if (anchor) view.scrollTop += anchor.getBoundingClientRect().top - anchorTop;
}

// firstVisibleFrom is the first element at or after `from` that reaches into
// the viewport: the row the reader is on, which has to stay where it is.
function firstVisibleFrom(view: HTMLElement, from: Node | null): HTMLElement | null {
  const top = view.getBoundingClientRect().top;
  for (let node = from; node; node = node.nextSibling) {
    if (node instanceof HTMLElement && node.getBoundingClientRect().bottom > top) return node;
  }
  return null;
}
