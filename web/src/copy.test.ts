import { describe, expect, it } from "vitest";
import { T } from "./copy";

describe("copy templates (§17)", () => {
  it("fills the templates", () => {
    expect(T.matches(12)).toBe("12 matches");
    expect(T.storyDoneDenied("STORY-40")).toBe(
      "Couldn't move STORY-40 to Done. Complete all child tasks and their checkpoints first.",
    );
    expect(T.taskDoneDenied("TASK-7")).toBe(
      "Couldn't move TASK-7 to Done. No agent has reported it complete.",
    );
    expect(T.genericStatus("In progress")).toBe(
      "Couldn't update status. The item remains In progress.",
    );
    expect(T.agentNotInstalled("Cursor")).toBe("Cursor isn't installed on this computer.");
    expect(T.agentNotSignedIn("Codex", "codex login")).toBe(
      "Codex isn't signed in. Run `codex login` in a terminal.",
    );
    expect(T.superpowersMissing("agy")).toBe(
      "Install the superpowers plugin for agy to run orchestrators.",
    );
    expect(T.catalogStale("3h", "timeout")).toBe(
      "Model list from 3h ago. Couldn't refresh: timeout",
    );
    expect(T.modelGone("claude-opus-4-1", "Claude")).toBe(
      "claude-opus-4-1 is no longer offered by Claude.",
    );
    expect(T.effortUnavailable("xhigh", "Sonnet 4.6")).toBe(
      "xhigh isn't available for Sonnet 4.6; using the default.",
    );
    expect(T.cancelOrchestrator("auth-epic-orchestrator", 3)).toBe(
      "Cancel auth-epic-orchestrator and its 3 agents?",
    );
    expect(T.defaultLevel("high")).toBe("Default (high)");
    expect(T.agentName("investigate-login-crash")).toBe("Agent name: investigate-login-crash");
    expect(T.selected("endurio-chat, endurio-app")).toBe("Selected: endurio-chat, endurio-app");
    expect(T.scannedAgo("2h")).toBe("Scanned 2h ago");
    expect(T.startedFrom("SPIKE-3")).toBe("Started from SPIKE-3");
    expect(T.finished(2)).toBe("Finished (2)");
    expect(T.colHeader("In progress", 8)).toBe("In progress · 8");
    expect(T.colTooltip(8, 13)).toBe("8 of 13 items");
    expect(T.agentsTooltip(4)).toBe("4 agents working in this item and its children.");
    expect(T.typeHint("Spikes")).toBe(
      "Spikes have no task cards yet. Switch Card level to Top-level items to see them.",
    );
    expect(T.laneFinished(6, 4, 2, "tasks")).toBe("All 6 tasks finished · 4 done, 2 cancelled.");
    expect(T.laneDone(6, "tasks")).toBe("All 6 tasks done.");
    expect(T.progress(3, 5, "tasks")).toBe("3 of 5 tasks done");
    expect(T.blockedBy("TASK-98", 1)).toBe("Blocked by TASK-98 +1");
    expect(T.blockedBy("TASK-98", 0)).toBe("Blocked by TASK-98");
    expect(T.needs(1)).toBe("Needs 1");
    expect(T.needsYouButton(3)).toBe("Needs you 3");
    expect(T.laneHeader(9, "tasks", 2, 1)).toBe("9 tasks · 2 need you · 1 blocked");
    expect(T.laneHeader(3, "tasks", 0, 0)).toBe("3 tasks");
    expect(T.confirmNRepos(2)).toBe("Confirm 2 repositories");
    expect(T.approveSectionRow("Data model")).toBe('Approve "Data model"');
    expect(T.duplicateOf("EPIC-4")).toBe("Duplicate of EPIC-4");
    expect(T.reason("the sync queue lives in the app's data layer.")).toBe(
      "Reason: the sync queue lives in the app's data layer.",
    );
    expect(T.requestedBy("offline-spike-orchestrator", "12 min ago")).toBe(
      "Requested by offline-spike-orchestrator · 12 min ago",
    );
    expect(T.proposedBy("offline-spike-orchestrator", "3 min ago")).toBe(
      "Proposed by offline-spike-orchestrator · 3 min ago",
    );
    expect(T.advice("codex/gpt-6-astra (high)", "9s", "12.3k", "$0.04")).toBe(
      "Advice · codex/gpt-6-astra (high) · 9s · 12.3k · $0.04",
    );
    expect(T.advice("claude/claude-fable-5-1", "", "", "")).toBe(
      "Advice · claude/claude-fable-5-1",
    );
  });
});
