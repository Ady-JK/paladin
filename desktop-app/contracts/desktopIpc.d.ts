import { type PaladinBridge } from "./desktopBridge";
import { type VoiceEvent } from "./voice";

type Core = NonNullable<PaladinBridge["core"]>;
type Browser = NonNullable<PaladinBridge["browser"]>;
type Voice = NonNullable<PaladinBridge["voice"]>;

// Channel names and signatures shared by main and preload. The bridge remains
// the renderer's public capability API. These declarations do not validate
// incoming runtime values; privileged handlers retain their existing guards.
export interface DesktopIpcRequests {
  "agent:invoke": PaladinBridge["invoke"];
  "core:connection": Core["connection"];
  "core:setConnection": Core["setConnection"];
  "app:metrics": NonNullable<PaladinBridge["metrics"]>;
  "app:takePendingOpen": NonNullable<PaladinBridge["takePendingOpen"]>;
  "dialog:pickDirectory": NonNullable<PaladinBridge["dialog"]>["pickDirectory"];
  "views:ensure": PaladinBridge["views"]["ensure"];
  "views:show": PaladinBridge["views"]["show"];
  "views:setBounds": PaladinBridge["views"]["setBounds"];
  "views:snapshot": PaladinBridge["views"]["snapshot"];
  "views:navigate": PaladinBridge["views"]["navigate"];
  "views:reload": PaladinBridge["views"]["reload"];
  "views:back": PaladinBridge["views"]["back"];
  "views:forward": PaladinBridge["views"]["forward"];
  "views:drop": PaladinBridge["views"]["drop"];
  "views:setTheme": PaladinBridge["views"]["setTheme"];
  "shell:openExternal": PaladinBridge["shell"]["openExternal"];
  "window:minimize": PaladinBridge["windows"]["minimize"];
  "window:toggleMaximize": PaladinBridge["windows"]["toggleMaximize"];
  "window:close": PaladinBridge["windows"]["close"];
  "window:isMaximized": PaladinBridge["windows"]["isMaximized"];
  "browser:open": Browser["open"];
  "browser:action": NonNullable<Browser["action"]>;
  "browser:control": NonNullable<Browser["control"]>;
  "browser:show": Browser["show"];
  "browser:setBounds": Browser["setBounds"];
  "browser:drop": Browser["drop"];
  "browser:pick": Browser["pick"];
  "browser:cancelPick": Browser["cancelPick"];
  "browser:getNotes": Browser["getNotes"];
  "browser:clearNotes": Browser["clearNotes"];
  "voice:overview": Voice["overview"];
  "voice:start": Voice["start"];
  "voice:stop": Voice["stop"];
  "voice:cancel": Voice["cancel"];
  "voice:openFolder": Voice["openFolder"];
}

export interface DesktopIpcSends {
  "voice:audio": Parameters<Voice["audio"]>;
}

type PersonalViewState = {
  name: string;
  url: string;
  title: string;
  canGoBack: boolean;
  canGoForward: boolean;
};

export type DesktopIpcEvents = {
  "agent:event": [message: unknown];
  "app:open-session": [sessionId: string];
  "views:state": [state: PersonalViewState];
  "voice:event": [event: VoiceEvent];
  "window:resized": [];
};

export interface DesktopEventSender {
  send<C extends keyof DesktopIpcEvents>(channel: C, ...args: DesktopIpcEvents[C]): void;
}

// A compile-time view of Electron's transport. It exposes no extra renderer
// capabilities and keeps request/reply, audio sends and pushed events distinct.
export interface DesktopIpcRenderer {
  invoke<C extends keyof DesktopIpcRequests>(
    channel: C,
    ...args: Parameters<DesktopIpcRequests[C]>
  ): Promise<Awaited<ReturnType<DesktopIpcRequests[C]>>>;
  send<C extends keyof DesktopIpcSends>(channel: C, ...args: DesktopIpcSends[C]): void;
  on<C extends keyof DesktopIpcEvents>(
    channel: C,
    listener: (event: unknown, ...args: DesktopIpcEvents[C]) => void,
  ): void;
  removeListener<C extends keyof DesktopIpcEvents>(
    channel: C,
    listener: (event: unknown, ...args: DesktopIpcEvents[C]) => void,
  ): void;
}
