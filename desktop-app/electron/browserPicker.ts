// Runs inside the web page; keep runtime dependencies out of this callback.
import { type BrowserElement } from "../contracts/browser";

export function pickBrowserElement(eventName: string): Promise<BrowserElement | null> {
  return new Promise((resolve) => {
    const cover = document.createElement("div");
    cover.dataset.paladinPicker = "";
    Object.assign(cover.style, {
      position: "fixed",
      inset: "0",
      zIndex: "2147483646",
      cursor: "crosshair",
      background: "transparent",
    });
    const outline = document.createElement("div");
    Object.assign(outline.style, {
      position: "fixed",
      zIndex: "2147483647",
      pointerEvents: "none",
      border: "2px solid #8b7bd2",
      borderRadius: "4px",
      background: "rgba(139, 123, 210, 0.12)",
      display: "none",
    });
    document.documentElement.append(cover, outline);
    let hovered: Element | null = null;
    const at = (x: number, y: number): Element | null => {
      cover.style.pointerEvents = "none";
      const found = document.elementFromPoint(x, y);
      cover.style.pointerEvents = "auto";
      return found === outline ? null : found;
    };
    const move = (event: PointerEvent): void => {
      hovered = at(event.clientX, event.clientY);
      if (!hovered) {
        outline.style.display = "none";
        return;
      }
      const rect = hovered.getBoundingClientRect();
      Object.assign(outline.style, {
        display: "block",
        left: `${rect.left}px`,
        top: `${rect.top}px`,
        width: `${rect.width}px`,
        height: `${rect.height}px`,
      });
    };
    const selector = (element: Element): string => {
      const parts: string[] = [];
      for (let node: Element | null = element; node; node = node.parentElement) {
        if (node.id && document.querySelectorAll(`#${CSS.escape(node.id)}`).length === 1) {
          parts.unshift(`#${CSS.escape(node.id)}`);
          break;
        }
        const tag = node.tagName.toLowerCase();
        const parent: Element | null = node.parentElement;
        const peers = parent ? Array.from(parent.children).filter((child) => child.tagName.toLowerCase() === tag) : [];
        const position = peers.length > 1 ? `:nth-of-type(${peers.indexOf(node) + 1})` : "";
        parts.unshift(tag + position);
      }
      return parts.join(" > ");
    };
    const finish = (value: BrowserElement | null): void => {
      cover.removeEventListener("pointermove", move);
      cover.removeEventListener("click", click);
      window.removeEventListener(eventName, cancel);
      window.removeEventListener("keydown", keydown, true);
      cover.remove();
      outline.remove();
      resolve(value);
    };
    const cancel = (): void => finish(null);
    const keydown = (event: KeyboardEvent): void => {
      if (
        event
          .composedPath()
          .some((node) => node instanceof HTMLElement && node.dataset.paladinAnnotationRoot !== undefined)
      )
        return;
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopImmediatePropagation();
        finish(null);
      }
    };
    const click = (event: MouseEvent): void => {
      event.preventDefault();
      event.stopImmediatePropagation();
      const element = at(event.clientX, event.clientY) ?? hovered;
      if (!element) return;
      const rawText = element instanceof HTMLElement ? element.innerText : element.textContent;
      const text = (rawText ?? "").replace(/\s+/g, " ").trim().slice(0, 160);
      const fieldLabel =
        element instanceof HTMLInputElement ||
        element instanceof HTMLTextAreaElement ||
        element instanceof HTMLSelectElement
          ? Array.from(element.labels ?? [])
              .map((label) => label.innerText)
              .join(" ")
          : "";
      finish({
        url: location.href,
        selector: selector(element),
        tag: element.tagName.toLowerCase(),
        label: (
          element.getAttribute("aria-label") ||
          fieldLabel ||
          element.getAttribute("alt") ||
          element.getAttribute("title") ||
          element.getAttribute("placeholder") ||
          ""
        ).slice(0, 160),
        text,
      });
    };
    cover.addEventListener("pointermove", move);
    cover.addEventListener("click", click);
    window.addEventListener(eventName, cancel, { once: true });
    window.addEventListener("keydown", keydown, true);
  });
}
