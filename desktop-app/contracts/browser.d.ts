// Browser messages and values shared across the desktop/host boundary.
// These declarations carry no Electron or Playwright runtime capabilities.
export type BrowserActionOptions = {
  framePath?: string[];
  targetSelector?: string;
  deltaX?: number;
  deltaY?: number;
  width?: number;
  height?: number;
  mobile?: boolean;
  accept?: boolean;
  waitState?: "visible" | "hidden" | "attached" | "detached";
};

export type BrowserRequest = BrowserActionOptions & {
  event: "browser/request";
  id: string;
  sessionId: string;
  action: string;
  downloadId?: string;
  files?: { name: string; mimeType: string; data: string }[];
  tabId?: string;
  fromUser?: boolean;
  url?: string;
  selector?: string;
  role?: string;
  name?: string;
  text?: string;
  key?: string;
  value?: string;
  fullPage?: boolean;
  // privateNetwork is the user's "Private and internal networks" switch,
  // sent with every request from the core.
  privateNetwork?: boolean;
};

export type BrowserReply = {
  id: string;
  ok: boolean;
  result?: unknown;
  imageBase64?: string;
  fileBase64?: string;
  fileName?: string;
  error?: string;
};

export type BrowserState = {
  event:
    | "browser/opened"
    | "browser/closed"
    | "browser/navigated"
    | "browser/annotations"
    | "browser/activity"
    | "browser/tabs"
    | "browser/control"
    | "browser/dialog";
  sessionId: string;
  url?: string | undefined;
  count?: number;
  dialog?: { type: string; message: string; defaultValue: string } | null;
  tabId?: string;
  tabs?: { id: string; title: string; url: string; active: boolean }[];
  control?: "agent" | "user";
};

export type BrowserBounds = { x: number; y: number; width: number; height: number };
export type BrowserElement = { url: string; selector: string; tag: string; label: string; text: string };
