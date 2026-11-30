type FollowInput = { readonly defaultPrevented: boolean };

// Input can be cancelled by listeners that run after the transcript's listener.
// Pending intent guards queued pins immediately; the frame commits it only
// after dispatch finishes and the event's final cancellation state is known.
export class TranscriptFollow {
  private pinned = true;
  private inputs: FollowInput[] = [];
  private frameQueued = false;

  constructor(
    private readonly scheduleFrame: (callback: () => void) => void,
    private readonly changed: () => void,
  ) {}

  get following(): boolean {
    return this.pinned && this.inputs.every((event) => event.defaultPrevented);
  }

  pin(): void {
    this.inputs = [];
    this.pinned = true;
  }

  unpin(): void {
    this.inputs = [];
    this.pinned = false;
  }

  leaveOnInput(event: FollowInput): void {
    if (event.defaultPrevented) return;
    this.inputs.push(event);
    if (this.frameQueued) return;
    this.frameQueued = true;
    this.scheduleFrame(() => {
      this.frameQueued = false;
      const inputs = this.inputs;
      this.inputs = [];
      if (inputs.length === 0) return;
      if (inputs.some((event) => !event.defaultPrevented)) this.pinned = false;
      this.changed();
    });
  }
}
