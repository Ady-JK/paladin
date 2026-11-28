// Catalog changes may insert, remove or reorder rows. Reuse keyed elements
// and patch their contents so unrelated controls, focus and text selections
// survive. Status-only updates bypass this catalog reconciliation entirely.
function key(node: Node): string {
  if (!(node instanceof Element)) return "";
  for (const name of [
    "data-session-row",
    "data-recent-row",
    "data-child",
    "data-cwd",
    "data-kids-of",
    "data-kids-toggle",
    "data-forks-of",
    "id",
  ]) {
    if (node.hasAttribute(name)) return `${name}:${node.getAttribute(name)}`;
  }
  return "";
}

function compatible(a: Node, b: Node): boolean {
  return a.nodeType === b.nodeType && a.nodeName === b.nodeName;
}

function patch(parent: Node, next: Node): void {
  const keyed = new Map(
    Array.from(parent.childNodes)
      .filter((node) => key(node))
      .map((node) => [key(node), node]),
  );
  const keep = new Set<Node>();
  let position = parent.firstChild;
  for (const fresh of Array.from(next.childNodes)) {
    const id = key(fresh);
    let node: Node | undefined = id ? keyed.get(id) : position && !key(position) ? position : undefined;
    if (!node || !compatible(node, fresh)) node = fresh.cloneNode(true);
    if (node !== position) parent.insertBefore(node, position);
    keep.add(node);
    if (node instanceof Element && fresh instanceof Element) {
      for (const name of node.getAttributeNames()) if (!fresh.hasAttribute(name)) node.removeAttribute(name);
      for (const name of fresh.getAttributeNames()) {
        if (node.getAttribute(name) !== fresh.getAttribute(name)) node.setAttribute(name, fresh.getAttribute(name)!);
      }
      patch(node, fresh);
    } else if (node.nodeValue !== fresh.nodeValue) node.nodeValue = fresh.nodeValue;
    position = node.nextSibling;
  }
  for (const node of Array.from(parent.childNodes)) if (!keep.has(node)) parent.removeChild(node);
}

export function reconcileHtml(target: HTMLElement, html: string): void {
  const template = document.createElement("template");
  template.innerHTML = html;
  patch(target, template.content);
}
