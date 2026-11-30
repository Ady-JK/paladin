// The agent browser's guest preload has only this synchronous capability.
// It deliberately does not share the privileged desktop bridge/channel set.
export type BrowserPromptReply = string | null;

export interface BrowserPromptRenderer {
  sendSync(channel: "paladin-browser-prompt", message: string, value: string): BrowserPromptReply;
}
