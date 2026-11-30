import * as api from "../../core/api";
import { escapeAttr, escapeHtml } from "../../core/format";
import type { RunningJob } from "../../core/types";
import { icon } from "../../icons";
import { toast } from "../../ui/toast";
import { formatElapsed } from "../workingBar";
import type { JobsTab } from "./types";
import { errorText } from "./utils";

// newJobsTab builds the "Running commands" tab. The pane owns the job list and
// when to refresh it; the tab only reports a refresh click or a stop request.
export function newJobsTab(
  sessionId: string,
  key: string,
  onRefresh: () => void,
  onStop: (jobId: string) => void,
): JobsTab {
  const body = document.createElement("div");
  body.className = "pane-jobs";
  body.innerHTML =
    `<div class="jobs-head"><span>Running commands</span><button type="button" class="jobs-refresh" title="Refresh">${icon("rl-pulse", "h-3.5 w-3.5")}</button></div>` +
    `<div class="jobs-list"></div>` +
    `<p class="jobs-note">Stop anything the agent left running. The agent is told which command you stopped.</p>`;
  const tab: JobsTab = { kind: "jobs", key, sessionId, title: "Running", body };
  body.querySelector<HTMLButtonElement>(".jobs-refresh")!.addEventListener("click", onRefresh);
  body.addEventListener("click", (event) => {
    const id = (event.target as HTMLElement).closest<HTMLElement>("[data-kill]")?.dataset.kill;
    if (id) onStop(id);
  });
  return tab;
}

export function paintJobsTab(tab: JobsTab, jobs: readonly RunningJob[]): void {
  const list = tab.body.querySelector<HTMLElement>(".jobs-list")!;
  const mine = jobs.filter((job) => job.sessionId === tab.sessionId);
  if (!mine.length) {
    list.innerHTML = `<p class="jobs-empty">Nothing is running.</p>`;
    return;
  }
  list.innerHTML = mine
    .map(
      (job) =>
        `<div class="job-row">` +
        `<div class="job-main"><code class="job-cmd" title="${escapeAttr(job.command)}">${escapeHtml(job.command)}</code>` +
        `<span class="job-meta">${escapeHtml(formatElapsed(job.elapsedMs))}${job.auto ? " · auto" : ""}</span></div>` +
        `<button type="button" class="job-kill" data-kill="${escapeAttr(job.id)}" title="Stop this command">${icon("pause", "h-3 w-3")}<span>Stop</span></button>` +
        `</div>`,
    )
    .join("");
}

// stopJob asks the core to stop one command and reports the outcome. It returns
// whether the command was stopped, so the caller can refresh its list.
export async function stopJob(id: string): Promise<boolean> {
  try {
    await api.killJob(id);
  } catch (error) {
    toast(`Could not stop the command: ${errorText(error)}`, "error");
    return false;
  }
  toast("Stopped the command; the agent will be told.");
  return true;
}
