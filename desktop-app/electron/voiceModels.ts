// Local model discovery and metadata validation, separate from worker lifetime.
import { readFileSync, readdirSync, statSync } from "node:fs";
import path from "node:path";
import { type VoiceModel } from "../contracts/voice";

const MODEL_ID = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const STREAMING_ARCHS = new Set([2, 4, 5]);

// The bundled root comes first. Missing roots and invalid entries are skipped
// so one unavailable model cannot hide the other installed choices.
export function discoverVoiceModels(roots: string[]): VoiceModel[] {
  const found = new Map<string, VoiceModel>();
  for (const [index, root] of roots.entries()) {
    let names: string[];
    try {
      names = readdirSync(root);
    } catch {
      continue;
    }
    for (const name of names) {
      const dir = path.join(root, name);
      try {
        if (!statSync(dir).isDirectory()) continue;
      } catch {
        continue;
      }
      const model = readModel(dir, index === 0 ? "bundled" : "user");
      if (!model) continue;
      // A bundled model wins over a user copy with the same id.
      if (!found.has(model.id)) found.set(model.id, model);
    }
  }
  return [...found.values()].sort((a, b) => a.arch - b.arch || a.label.localeCompare(b.label));
}

function readModel(dir: string, source: "bundled" | "user"): VoiceModel | null {
  let raw: unknown;
  try {
    const text = readFileSync(path.join(dir, "model.json"), "utf8");
    if (text.length > 64 << 10) return null;
    raw = JSON.parse(text);
  } catch {
    return null;
  }
  if (!raw || typeof raw !== "object") return null;
  const record = raw as Record<string, unknown>;
  const id = typeof record.id === "string" ? record.id : "";
  const label = typeof record.label === "string" ? record.label.trim() : "";
  const arch = typeof record.arch === "number" ? record.arch : -1;
  if (!MODEL_ID.test(id) || !label || label.length > 120 || !STREAMING_ARCHS.has(arch)) return null;
  return {
    id,
    label,
    arch,
    language: typeof record.language === "string" && record.language ? record.language : "en",
    description: typeof record.description === "string" ? record.description.slice(0, 240) : undefined,
    source,
  };
}
