import { type VoiceEvent } from "../contracts/voice";

// Validate before worker data changes manager state; retain optional and extra
// fields so valid messages reach subscribers without coercion or copying.
export function isVoiceEvent(value: unknown): value is VoiceEvent {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const event = value as Record<string, unknown>;
  switch (event.event) {
    case "ready":
    case "line":
    case "stopped":
    case "cancelled":
    case "error":
      break;
    default:
      return false;
  }
  for (const field of ["id", "text", "message", "dir"] as const) {
    if (event[field] !== undefined && typeof event[field] !== "string") return false;
  }
  for (const field of ["index", "latencyMs", "arch"] as const) {
    if (event[field] !== undefined && typeof event[field] !== "number") return false;
  }
  if (event.complete !== undefined && typeof event.complete !== "boolean") return false;
  return true;
}
