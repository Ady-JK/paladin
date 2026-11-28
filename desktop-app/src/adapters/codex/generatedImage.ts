import { tryParseJson } from "../../core/format";
import type { ToolInfo } from "../../core/types";
import { mountImage } from "../../features/mediaGallery";

export function createGeneratedImage(sessionId: string, tool: ToolInfo): HTMLElement {
  const card = document.createElement("div");
  card.className = "generated-image";
  card.setAttribute("aria-label", "Generated image");
  updateGeneratedImage(sessionId, card, tool);
  return card;
}

export function updateGeneratedImage(sessionId: string, card: HTMLElement, tool: ToolInfo): void {
  const result = tryParseJson(tool.result);
  const path =
    result?.status === "completed" && !result.error && typeof result.saved_path === "string" ? result.saved_path : "";
  if (tool.status === "ok" && path) {
    if (card.dataset.generatedPath === path) return;
    card.replaceChildren();
    card.dataset.generatedPath = path;
    mountImage(card, sessionId, path, "Generated image");
    const caption = document.createElement("div");
    caption.className = "generated-image-caption";
    caption.textContent = path.split(/[\\/]/).pop() || "Generated image";
    caption.title = path;
    card.append(caption);
  } else if (!card.dataset.generatedPath) {
    card.textContent =
      tool.status === "running"
        ? "Generating image…"
        : tool.status === "failed"
          ? "Image generation failed."
          : "Generated image is unavailable.";
  }
}
