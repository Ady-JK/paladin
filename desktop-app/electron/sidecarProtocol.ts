import { type HostMessage } from "../contracts/host";

type DecodedHostLine =
  | { kind: "ignore" }
  | { kind: "invalidJson" }
  | { kind: "unexpectedValue" }
  | { kind: "event"; message: HostMessage }
  | { kind: "malformedReply"; id: string }
  | { kind: "reply"; id: string; error: string | null; result: unknown };

// Decode the envelope only. Event precedence, unknown payloads and legacy ID
// coercion stay compatible; pending calls, diagnostics and timers belong to Sidecar.
export function decodeHostLine(line: string): DecodedHostLine {
  if (!line.trim()) return { kind: "ignore" };
  let value: unknown;
  try {
    value = JSON.parse(line);
  } catch {
    return { kind: "invalidJson" };
  }
  if (typeof value !== "object" || value === null || Array.isArray(value)) return { kind: "unexpectedValue" };
  const packet = value as Record<string, unknown>;
  if (typeof packet.event === "string") return { kind: "event", message: packet };
  if (packet.id === undefined) return { kind: "ignore" };
  const id = String(packet.id);
  if (typeof packet.ok !== "boolean") return { kind: "malformedReply", id };
  return { kind: "reply", id, error: packet.ok ? null : errorText(packet.error), result: packet.result };
}

function errorText(error: unknown): string {
  if (typeof error === "string" && error) return error;
  if (typeof error === "object" && error !== null && typeof (error as { message?: unknown }).message === "string") {
    return (error as { message: string }).message;
  }
  return "agent error";
}
