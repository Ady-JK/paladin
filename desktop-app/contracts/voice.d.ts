// Serializable voice messages shared by the renderer, preload and utility-process owner.
export type VoiceModel = {
  id: string;
  label: string;
  arch: number;
  language: string;
  description?: string | undefined;
  source: "bundled" | "user";
};

export type VoiceOverview = {
  available: boolean;
  models: VoiceModel[];
  runtime?: string;
};

export type VoiceEvent = {
  event: "ready" | "line" | "stopped" | "cancelled" | "error";
  index?: number;
  id?: string;
  text?: string;
  complete?: boolean;
  latencyMs?: number;
  message?: string;
  arch?: number;
  dir?: string;
};
