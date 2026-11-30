// The event fields read by desktop notifications. Optional fields and unknown
// metadata retain the existing loose envelope; consumers interpret payloads.
export interface HostEvent {
  event?: unknown;
  sessionId?: unknown;
  tool?: { name?: string; status?: string };
  approval?: { id?: string; state?: string; command?: string; path?: string };
  budget?: { state?: string; spent?: number; limit?: number };
  turn?: {
    cancelled?: boolean;
    stopped?: boolean;
    display?: string;
    message?: string;
    error?: string;
    parentSessionId?: string;
  };
  [extra: string]: unknown;
}

// A host line is a reply ({id, ok, result|error}) or an event. This declaration
// preserves the existing public transport type; it is not a runtime validator.
export type HostMessage = HostEvent & { id?: string | number; ok?: boolean; result?: unknown; error?: unknown };
