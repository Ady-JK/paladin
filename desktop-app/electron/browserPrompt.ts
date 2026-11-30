import { type BrowserPromptReply } from "../contracts/browserPrompt";
import { type BrowserPageActivity } from "./browserActions";

type PromptSource = {
  on(
    event: "ipc-message-sync",
    listener: (event: { returnValue: BrowserPromptReply }, channel: string, message: unknown, value: unknown) => void,
  ): unknown;
};

// The listener belongs to one guest WebContents. Resolve its activity on each
// message: Playwright attaches after view creation, and teardown removes it.
export function registerBrowserPrompt(
  contents: PromptSource,
  activity: () => Pick<BrowserPageActivity, "receiveDialog"> | null | undefined,
): void {
  contents.on("ipc-message-sync", (event, channel, message: unknown, value: unknown) => {
    if (channel !== "paladin-browser-prompt") {
      event.returnValue = null;
      return;
    }
    const receiver = activity();
    if (
      !receiver ||
      typeof message !== "string" ||
      typeof value !== "string" ||
      message.length > 16000 ||
      value.length > 2000
    ) {
      event.returnValue = null;
      return;
    }
    receiver.receiveDialog({
      type: () => "prompt",
      message: () => message,
      defaultValue: () => value,
      accept: (text = "") => {
        event.returnValue = String(text).slice(0, 16000);
        return Promise.resolve();
      },
      dismiss: () => {
        event.returnValue = null;
        return Promise.resolve();
      },
    });
  });
}
