import { type BrowserBounds, type BrowserRequest } from "../contracts/browser";
import { validSessionId } from "./guestPolicy";

export function requireSessionId(value: unknown): string {
  if (!validSessionId(value)) throw new Error("browser: invalid session");
  return value;
}

// Decode only the fields the user-facing browser toolbar may send. The
// agent browser has its own request path and cannot supply this trusted flag.
export function browserUserAction(sessionId: unknown, raw: unknown, nextID: () => string): BrowserRequest {
  const id = requireSessionId(sessionId);
  if (!raw || typeof raw !== "object") throw new Error("browser: invalid request");
  const args = raw as Record<string, unknown>;
  if (
    typeof args.action !== "string" ||
    ![
      "tabs",
      "new_tab",
      "switch_tab",
      "close_tab",
      "back",
      "forward",
      "reload",
      "viewport",
      "diagnostics",
      "dialog",
    ].includes(args.action)
  )
    throw new Error("browser: unsupported user action");
  const req: BrowserRequest = {
    event: "browser/request",
    id: nextID(),
    sessionId: id,
    action: args.action,
    fromUser: true,
  };
  if (typeof args.tabId === "string") req.tabId = args.tabId;
  if (typeof args.url === "string") req.url = args.url;
  if (typeof args.width === "number") req.width = args.width;
  if (typeof args.height === "number") req.height = args.height;
  if (typeof args.mobile === "boolean") req.mobile = args.mobile;
  if (typeof args.accept === "boolean") req.accept = args.accept;
  if (typeof args.text === "string") req.text = args.text.slice(0, 16000);
  return req;
}

export function isViewBounds(value: unknown): value is BrowserBounds {
  if (typeof value !== "object" || value === null) return false;
  const { x, y, width, height } = value as Record<string, unknown>;
  const finite = (n: unknown): n is number => typeof n === "number" && Number.isFinite(n);
  return finite(x) && finite(y) && finite(width) && finite(height) && width >= 0 && height >= 0;
}
