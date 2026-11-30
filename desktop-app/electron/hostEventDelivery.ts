import { type BrowserReply, type BrowserRequest } from "../contracts/browser";
import { type HostMessage } from "../contracts/host";
import { remoteOpenRefusal } from "./browserPolicy";

type ReplyHost = {
  invoke(method: "browserReply", reply: BrowserReply): Promise<unknown>;
};

type DeliveryOptions = {
  currentHost: () => ReplyHost;
  isRemote: () => boolean;
  execute: (request: BrowserRequest) => Promise<BrowserReply>;
  forward: (message: HostMessage) => void;
  onReplyError: (error: unknown) => void;
};

export function createHostEventDelivery(options: DeliveryOptions): (message: HostMessage) => void {
  return (msg) => {
    if (msg.event === "browser/request") {
      if (typeof msg.id !== "string" || typeof msg.sessionId !== "string" || typeof msg.action !== "string") return;
      // Browser work may finish after a connection switch. Its result belongs
      // to the requesting host, even when that host has since stopped.
      const host = options.currentHost();
      const req = { ...msg, fromUser: false } as BrowserRequest;
      if (options.isRemote()) {
        // A remote core does not decide this computer's network access.
        req.privateNetwork = false;
        const refusal =
          (req.action === "open" || req.action === "new_tab") && typeof req.url === "string"
            ? remoteOpenRefusal(req.url)
            : "";
        if (refusal) {
          void host.invoke("browserReply", { id: req.id, ok: false, error: refusal }).catch(options.onReplyError);
          return;
        }
      }
      void options.execute(req).then((reply) => host.invoke("browserReply", reply).catch(options.onReplyError));
      return;
    }
    options.forward(msg);
  };
}
