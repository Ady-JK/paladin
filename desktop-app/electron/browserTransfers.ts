import { mkdtempSync } from "node:fs";
import { readFile, rm } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { randomUUID } from "node:crypto";
import type { Session, DownloadItem, Event as ElectronEvent } from "electron";

export const MAX_BROWSER_TRANSFER = 8 << 20;
type DownloadRecord = { id: string; name: string; state: string; bytes: number; file: string; item: DownloadItem };

// Electron stores only in its own temporary directory. The core receives
// bounded bytes and persists them in the owning session, including SSH mode.
export class BrowserTransfers {
  private readonly root = mkdtempSync(path.join(os.tmpdir(), "paladin-downloads-"));
  private readonly downloads = new Map<string, DownloadRecord>();
  private disposed = false;

  private readonly onDownload: (event: ElectronEvent, item: DownloadItem) => void;
  constructor(private readonly jar: Session) {
    this.onDownload = (event, item) => {
      if (this.disposed || this.downloads.size >= 16 || item.getTotalBytes() > MAX_BROWSER_TRANSFER) {
        event.preventDefault();
        return;
      }
      const id = randomUUID();
      const record: DownloadRecord = {
        id,
        name: path.basename(item.getFilename()).slice(0, 200),
        state: "progressing",
        bytes: 0,
        file: path.join(this.root, id),
        item,
      };
      this.downloads.set(id, record);
      item.setSavePath(record.file);
      item.on("updated", () => {
        record.bytes = item.getReceivedBytes();
        if (record.bytes > MAX_BROWSER_TRANSFER) {
          record.state = "too_large";
          item.cancel();
        }
      });
      item.once("done", (_event, state) => {
        record.state = record.state === "too_large" ? record.state : state;
        record.bytes = item.getReceivedBytes();
      });
    };
    jar.on("will-download", this.onDownload);
  }

  list(): object[] {
    return [...this.downloads.values()].map(({ id, name, state, bytes }) => ({ id, name, state, bytes }));
  }

  async read(id: string): Promise<{ fileBase64: string; fileName: string; result: object }> {
    const record = this.downloads.get(id);
    if (!record || record.state !== "completed") throw new Error("download is not complete; inspect downloads first");
    const bytes = await readFile(record.file);
    if (bytes.length > MAX_BROWSER_TRANSFER) throw new Error("download exceeds 8 MiB");
    return {
      fileBase64: bytes.toString("base64"),
      fileName: record.name,
      result: { id, name: record.name, size: bytes.length },
    };
  }

  close(): void {
    this.disposed = true;
    this.jar.removeListener("will-download", this.onDownload);
    for (const record of this.downloads.values()) if (record.state === "progressing") record.item.cancel();
    void rm(this.root, { recursive: true, force: true }).catch(() => undefined);
    this.downloads.clear();
  }
}
