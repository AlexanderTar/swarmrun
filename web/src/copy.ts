import { sha7 } from "./logic/format";
import type { AgentKind, ItemStatus, ItemType, Role, SessionState } from "./types";

export const STATUS_LABEL: Record<ItemStatus, string> = {
  draft: "Draft",
  ready: "Ready",
  in_progress: "In progress",
  blocked: "Blocked",
  in_review: "In review",
  awaiting_approval: "Awaiting approval",
  done: "Done",
  cancelled: "Cancelled",
};

export const TYPE_LABEL: Record<ItemType, string> = {
  epic: "Epic",
  story: "Story",
  task: "Task",
  bug: "Bug",
  spike: "Spike",
  chore: "Chore",
};
export const ITEM_TYPE_LABEL = TYPE_LABEL;
export const TYPE_PLURAL: Record<ItemType, string> = {
  epic: "Epics",
  story: "Stories",
  task: "Tasks",
  bug: "Bugs",
  spike: "Spikes",
  chore: "Chores",
};

export const ROLE_LABEL: Record<Role | "advisor", string> = {
  orchestrator: "Orchestrator",
  advisor: "Advisor",
  coder: "Coder",
  reviewer: "Reviewer",
  ui_reviewer: "UI reviewer",
  researcher: "Researcher",
  debugger: "Debugger",
  mechanical: "Mechanical",
  designer: "Designer",
};

export const ROLE_EMOJI: Record<Role, string> = {
  orchestrator: "🧭",
  coder: "💻",
  reviewer: "🔍",
  ui_reviewer: "🎨",
  designer: "✏️",
  researcher: "📚",
  debugger: "🐛",
  mechanical: "🔧",
};

export const AGENT_LABEL: Record<AgentKind, string> = {
  claude: "Claude",
  codex: "Codex",
  agy: "Antigravity",
  cursor: "Cursor",
  muse: "Muse",
  grok: "Grok",
  fake: "Fake",
};
// README §19 troubleshooting: how each agent signs in.
export const AGENT_LOGIN_CMD: Record<AgentKind, string> = {
  claude: "claude",
  codex: "codex login",
  agy: "agy",
  cursor: "cursor-agent login",
  muse: "muse login",
  grok: "grok login",
  fake: "true",
};

export const SESSION_LABEL: Record<
  | SessionState
  | "queued"
  | "waiting"
  | "stale"
  | "busy"
  | "preflight_failed"
  | "capacity_paused"
  | "resume_queued",
  string
> = {
  spawning: "Starting",
  running: "Running",
  pause_requested: "Pause requested",
  quiescing: "Finishing current step",
  stopping: "Stopping",
  paused: "Paused",
  interrupted: "Interrupted",
  completed: "Completed",
  failed: "Failed",
  crashed: "Crashed",
  cancelled: "Cancelled",
  queued: "Queued",
  waiting: "Waiting",
  stale: "No activity for 30 min",
  busy: "Busy · running a long task",
  preflight_failed: "Failed",
  capacity_paused: "Paused: over the agent limit",
  resume_queued: "Queued: waiting for a free slot",
};

export const C = {
  lowTokenOn: "Low-token mode is on",
  approveComment: "Comment (optional)",
  waiversInTree: (n: number, m: number) =>
    `${n} ${n === 1 ? "waiver" : "waivers"}, ${m} ${m === 1 ? "override" : "overrides"} in this tree`,
  waivedRow: (gate: string, reason: string) => `Waived: ${gate} — ${reason}`,
  overrideRow: (status: string, reason: string) => `Overridden to ${status} — ${reason}`,
  appTitle: "Swarm",
  signInHint: "Sign in to open the board.",
  email: "Email",
  password: "Password",
  signIn: "Sign in",
  signingIn: "Signing in…",
  signOut: "Sign out",
  account: "Account",
  connectedAssistants: "Connected assistants",
  connectedAssistantsHint:
    "Assistants and tokens that can use your board. Revoke one to cut it off right away.",
  wrongLogin: "Wrong email or password.",
  tooManyAttempts: (seconds?: number) => {
    if (seconds === undefined) return "Too many attempts. Try again later.";
    const m = Math.ceil(seconds / 60);
    return `Too many attempts. Try again in ${m} ${m === 1 ? "minute" : "minutes"}.`;
  },
  needsYou: "Needs you",
  newOrchestrator: "New orchestrator",
  newChore: "New chore",
  newItem: "New item",
  /** The New button reads just "New" on a phone, where the row is tight; its accessible name stays the full label. */
  newItemShort: "New",
  search: "Search name or key…",
  searchShort: "Search",
  type: "Type",
  status: "Status",
  all: "All",
  clearFilters: "Clear filters",
  filters: "Filters",
  hierarchy: "Hierarchy",
  kanban: "Kanban",
  dependencies: "Dependencies",
  cardLevel: "Card level",
  tasks: "Tasks",
  stories: "Stories",
  topLevel: "Top-level items",
  groupBy: "Group by",
  groupRoot: "Top-level item",
  flat: "Flat",
  moveTo: "Move to…",
  updating: "Updating…",
  // Board paging: the small row at the end of a view while the next page loads. Styled like the
  // other muted helper lines (design Type caption: --text-caption, --muted-foreground).
  loadingMore: "Loading more…",
  // Dependencies pages explicitly: the graph canvas never scrolls, so its toolbar carries a
  // control that loads one more page of top-level items per click.
  loadMore: "Load more",
  scope: "Scope",
  root: "Root",
  neighbourhood: "Neighbourhood",
  hops: "Hops",
  expandHop: "Expand one hop",
  fit: "Fit",
  reset: "Reset",
  find: "Find…",
  depLegend: "A → B: B waits for A",
  openRoot: "Open root",
  overview: "Overview",
  deps: "Deps",
  checkpoints: "Checkpoints",
  progress: "Progress",
  brief: "Brief",
  acceptance: "Acceptance",
  addCriterion: "Add criterion",
  add: "Add",
  blockedBy: "Blocked by",
  blocks: "Blocks",
  addDependency: "Add dependency",
  artifacts: "Artifacts",
  startOrchestrator: "Start orchestrator",
  queueOrchestrator: "Queue orchestrator",
  viewOrchestrator: "View orchestrator",
  terminal: "Terminal",
  openTerminal: "Open terminal",
  openOrchestratorTerminal: "Open orchestrator terminal",
  orchestratorPaused: "Orchestrator is paused. Resume it to continue.",
  orchestratorNotRunning: "Orchestrator isn't running.",
  needsYouMessage: "Waiting for your input",
  openAgentTerminal: "Open agent terminal",
  optionsOffered: "Options offered",
  writtenBySwarm: "Written by Swarm",
  approveSection: "Approve section",
  approvePlan: "Approve plan",
  approveReport: "Approve report",
  approveSwarmUpdate: "Approve update",
  approveMcpShare: "Approve MCP share",
  acceptEpic: "Finish epic",
  acceptFix: "Finish fix",
  createPrAutoMerge: "Create PR + auto-merge",
  createPr: "Create PR",
  mergeLocally: "Merge locally",
  awaitingMerge: "Awaiting merge",
  repos: "Repos",
  checksPassing: "✓ passing",
  checksFailing: "✗ failing",
  checksPending: "… pending",
  noChecks: "no checks",
  autoMergeOn: "auto-merge on",
  orchestratorFixing: "(orchestrator fixing)",
  merged: "merged",
  kept: "Kept",
  awaitingOrchestrator: "Awaiting merge — waiting for the orchestrator to open PRs.",
  closeSpike: "Close spike",
  closeSpikeRow: "Close spike?",
  requestChanges: "Request changes",
  sendChangeRequest: "Send change request",
  viewFullSpec: "View full spec",
  view: "View",
  showInHierarchy: "Show in hierarchy",
  createItem: "Create item",
  addStory: "Add story",
  addTask: "Add task",
  back: "← Back",
  cancel: "Cancel",
  keepRunning: "Keep running",
  tryAgain: "Try again",
  review: "Review",
  answer: "Answer",
  prompt: "Prompt",
  blocker: "Blocker",
  comment: "Comment",
  pause: "Pause",
  pauseGroup: "Pause group",
  pausing: "Pausing…",
  resume: "Resume",
  resuming: "Resuming…",
  acknowledge: "Acknowledge",
  retry: "Retry",
  agents: "Agents",
  priority: "Priority",
  advisor: "Advisor",
  noAdvisor: "No advisor",
  notSupported: "Not supported",
  defaultsFromSettings: "Defaults from Settings",
  workerRoles: "Worker Roles",
  customizeWorkerRoles: "Customize worker roles for this orchestrator",
  name: "Name",
  title: "Title",
  parent: "Parent",
  intent: "Intent",
  featureSpike: "Feature spike",
  choreIntent: "Chore",
  debugSpike: "Debug spike",
  featureCaption: "Creates a spike to explore this request and turn it into an epic.",
  debugCaption: "Creates a spike to find the root cause and turn it into a bug with a fix plan.",
  choreCaption:
    "Creates a top-level chore orchestrator for maintenance, refactoring, or general work.",
  repositories: "Repositories",
  repositoriesOptional: "Repositories (optional)",
  reposCaption: "The spike suggests repositories and asks you to confirm them.",
  choreReposCaption: "The orchestrator asks you to confirm repositories before it starts work.",
  reposEmpty: "No repositories found.",
  reposScanning: "Scanning repositories…",
  reposUnavailable: "Repositories unavailable.",
  selectRepoHint: "Click to select one or more repositories.",
  addFolder: "Add folder…",
  rescan: "Rescan",
  agent: "Agent",
  model: "Model",
  effort: "Effort",
  agentEffort: "Agent Effort",
  advisorModel: "Advisor model",
  close: "Close",
  openDetails: "Item details",
  requestOptional: "Request (optional)",
  additionalRequest: "Additional request (optional)",
  nameOptionalPlaceholder: "Optional if you write a request",
  nameOrRequestRequired: "Give a name or a request.",
  addImages: "Add files…",
  imagesNotSaved:
    "Started, but the attachments could not be saved. Share them with the orchestrator another way.",
  done: "Done",
  pastedImageName: "Pasted image.png",
  droppedImageName: "Dropped image.png",
  unnamedFileName: "Dropped file",
  requestImageHintMac: "⌘V pastes an image or file; dropping files adds them",
  requestImageHint: "Ctrl+V pastes an image or file; dropping files adds them",
  dropImages: "Drop files to attach",
  confirmRepositories: "Confirm repositories",
  proposed: "Proposed",
  suggestedAdditions: "Suggested additions",
  addAnother: "Add another",
  youSelected: "You selected",
  commentOptional: "Comment (optional)",
  questions: "Questions",
  approvals: "Approvals",
  noChangeNeeded: "No change needed",
  viewSpike: "View spike",
  viewItem: "View item",
  showTopLevel: "Show top-level items",
  context: "context",
  storiesCaption: "Stories within epics",
  unassignedLane: "Unassigned · Parent missing",
  // §17.3
  nameEmpty: "Enter a name containing a letter or number.",
  nameTaken: "This agent name is already in use.",
  chooseRepo: "Choose at least one repository.",
  scanning: "Scanning your home folder…",
  repoMissing: "Repository is unavailable. Choose another location.",
  repoDirty: "Has uncommitted changes. The orchestrator works in its own worktree.",
  notARepo: "No git repository found in this folder.",
  modelUnavailable: "Choose a model available for this agent.",
  chooseAgent: "Choose an agent.",
  neverScanned: "Never scanned",
  neverFetched: "Never fetched",
  launchFailure: "Couldn't start orchestrator. Your entries are saved.",
  imageTooMany: "Up to 10 attachments.",
  imagesTooLargeToSend:
    "The attachments are too large to send over remote access. Remove some and try again.",
  queuedCaption: "Starts when an agent slot becomes available.",
  orchestratorExists: "This item already has an orchestrator.",
  epicDone: "Accept this epic to mark it Done.",
  bugDone: "Accept this fix to mark it Done.",
  choreDone: "Accept this chore to mark it Done.",
  spikeDone: "This spike reaches Done after materialization.",
  awaitingNonSpike: "Only spikes can await approval.",
  cycle: "This dependency would create a cycle.",
  depHierarchy: "A task can't depend on its own story or epic.",
  staleRevision: "This item changed elsewhere. Showing its latest status.",
  staleApproval: "This request changed. Review the latest version.",
  emptyChange: "Add a comment describing what to change.",
  daemonDown: "Connection lost. Status changes are unavailable.",
  // §17.4
  noItems: "No work items yet.",
  filteredNone: "No items match these filters.",
  kanbanNoTasks: "No tasks yet. Open Hierarchy to add or inspect work.",
  kanbanNoStories: "No stories match. Stories belong to epics.",
  kanbanFiltered: "No tasks match these filters.",
  emptyColumn: "No items",
  noDeps: "No dependencies for this item.",
  noCheckpoints: "No checkpoints yet.",
  resolved: "Already resolved.",
  outsideView: "This item is outside the current view.",
  inboxEmpty: "Nothing needs your attention.",
  hiddenByFilters: "Hidden by the current filters.", // ruling F11, with clearFilters
} as const;

const joinParts = (parts: string[]) => parts.filter((p) => p !== "").join(" · ");

export const T = {
  messagesWaiting: (n: number) => `${n} ${n === 1 ? "message" : "messages"} waiting`,
  busyFor: (min: number) => `for ${min} min`,
  busyCompact: (waiting: number, min: number) =>
    joinParts([`Busy ${min} min`, waiting ? `${waiting} waiting` : ""]),
  // Kanban line 2: the card's first line already says "Busy".
  busyLine: (waiting: number, min: number) =>
    joinParts([`${min} min`, waiting ? `${waiting} waiting` : ""]),
  mergedLocally: (sha: string) => `merged locally ${sha7(sha)}`,
  toastItemCreated: (key: string) => `Created ${key}`,
  toastStarted: (name: string, key: string) => `Started ${name} on ${key}`,
  toastQueued: (name: string) => `Queued ${name}. It starts when an agent slot becomes available.`,
  toastMoved: (key: string, status: string) => `Moved ${key} to ${status}`,
  toastDepAdded: (key: string, blockedBy: string) => `${key} is now blocked by ${blockedBy}`,
  toastPaused: (name: string) => `Pausing ${name}`,
  toastPausedGroup: (name: string) => `Pausing ${name} and its agents`,
  toastResumed: (name: string) => `Resumed ${name}`,
  toastCancelled: (name: string) => `Cancelled ${name}`,
  toastAcked: (name: string) => `Acknowledged ${name}`,
  toastRetrying: (name: string) => `Retrying ${name}`,
  toastTerminal: (name: string) => `Opening terminal for ${name}`,
  toastApproved: (key: string) => (key ? `Approved ${key}` : "Approved"),
  toastSpikeClosed: (key: string) => `Closed ${key}`,
  toastChangesSent: (who: string) => `Sent change request to ${who}`,
  toastReposConfirmed: (n: number) => `Confirmed ${n} ${n === 1 ? "repository" : "repositories"}`,
  toastRepoAdded: (name: string) => `Added ${name}`,
  toastRescanned: (found: number, missing: number) =>
    missing ? `Found ${found} repositories · ${missing} missing` : `Found ${found} repositories`,
  reposNoLonger: (n: number) =>
    `${n} selected ${n === 1 ? "repository is" : "repositories are"} no longer available.`,
  matches: (n: number) => `${n} matches`,
  filtersActive: (n: number) => `Filters, ${n} active`,
  startedFrom: (key: string) => `Started from ${key}`,
  agentName: (kebab: string) => `Agent name: ${kebab}`,
  removeImage: (name: string) => `Remove ${name}`,
  imageCount: (n: number) => `${n} of 10`,
  imageTooLarge: (name: string) => `${name} is larger than 10 MB.`,
  imageUnsupported: (name: string) => `Swarm couldn't read ${name}.`,
  selected: (names: string) => `Selected: ${names}`,
  scannedAgo: (age: string) => `Scanned ${age} ago`,
  defaultLevel: (level: string) => `Default (${level})`,
  storyDoneDenied: (key: string) =>
    `Couldn't move ${key} to Done. Complete all child tasks and their checkpoints first.`,
  taskDoneDenied: (key: string) =>
    `Couldn't move ${key} to Done. No agent has reported it complete.`,
  genericStatus: (status: string) => `Couldn't update status. The item remains ${status}.`,
  agentNotInstalled: (agent: string) => `${agent} isn't installed on this computer.`,
  agentNotSignedIn: (agent: string, cmd: string) =>
    `${agent} isn't signed in. Run \`${cmd}\` in a terminal.`,
  superpowersMissing: (agent: string) =>
    `Install the superpowers plugin for ${agent} to run orchestrators.`,
  catalogStale: (age: string, error: string) =>
    `Model list from ${age} ago. Couldn't refresh: ${error}`,
  catalogNeverFetched: (error: string) => `Never fetched. Couldn't refresh: ${error}`,
  modelGone: (model: string, agent: string) => `${model} is no longer offered by ${agent}.`,
  effortUnavailable: (level: string, model: string) =>
    `${level} isn't available for ${model}; using the default.`,
  cancelOrchestrator: (name: string, n: number) => `Cancel ${name} and its ${n} agents?`,
  finished: (n: number) => `Finished (${n})`,
  colHeader: (label: string, n: number) => `${label} · ${n}`,
  colTooltip: (shown: number, total: number) => `${shown} of ${total} items`,
  topLevelLoaded: (shown: number, total: number) => `${shown} of ${total} top-level items`,
  agentsTooltip: (n: number) => `${n} agents working in this item and its children.`,
  typeHint: (typePlural: string) =>
    `${typePlural} have no task cards yet. Switch Card level to Top-level items to see them.`,
  laneFinished: (n: number, done: number, cancelled: number, unit: string) =>
    `All ${n} ${unit} finished · ${done} done, ${cancelled} cancelled.`,
  laneDone: (n: number, unit: string) => `All ${n} ${unit} done.`,
  progress: (done: number, total: number, unit: string) => `${done} of ${total} ${unit} done`,
  blockedBy: (first: string, extra: number) =>
    `Blocked by ${first}${extra > 0 ? ` +${extra}` : ""}`,
  needs: (n: number) => `Needs ${n}`,
  needsYouButton: (n: number) => `Needs you ${n}`,
  laneHeader: (n: number, unit: string, needYou: number, blocked: number) =>
    joinParts([
      `${n} ${unit}`,
      needYou > 0 ? `${needYou} need you` : "",
      blocked > 0 ? `${blocked} blocked` : "",
    ]),
  confirmNRepos: (n: number) => `Confirm ${n} repositories`,
  approveSectionRow: (title: string) => `Approve "${title}"`,
  duplicateOf: (key: string) => `Duplicate of ${key}`,
  reason: (r: string) => `Reason: ${r}`,
  requestedBy: (name: string, age: string) => `Requested by ${name} · ${age}`,
  proposedBy: (name: string, age: string) => `Proposed by ${name} · ${age}`,
  advice: (advisor: string, duration: string, tokens: string, cost: string) =>
    joinParts(["Advice", advisor, duration, tokens, cost]),
  advisorTotals: (tokens: string, cost: string) => joinParts(["Advisor", `${tokens} tokens`, cost]),
};

/** The Connected assistants sheet. */
export const G = {
  createdBy: (client: string) => `Created by ${client}`,
  createdByLong: (client: string, age: string) => `Created by ${client} (assistant) · ${age}`,
  activity: "Activity",
  you: "You",
  agentActor: "An agent",
  assistantChip: "Assistant",
  showMore: "Show more",
  didItemChanged: "changed it",
  didAgent: (agent: string) => (agent ? `controlled ${agent}` : "controlled an agent"),
  // Rows with no named actor (the user, an agent or Swarm itself): the payload doesn't say who, so no subject.
  itemChanged: "Changed",
  agentChanged: (agent: string) =>
    agent ? `${agent}'s state changed` : "An agent's state changed",
  requestResolved: (state: string) =>
    state === "changes_requested"
      ? "Request sent back"
      : state === "answered"
        ? "Question answered"
        : "Request resolved",
  didRequest: (kind: string, state: string) => {
    if (state === "changes_requested") return "sent it back";
    if (state === "answered") return "answered a question";
    if (state === "approved") {
      if (kind === "approve_plan") return "approved the plan";
      if (kind === "approve_section") return "approved the spec";
      if (kind === "approve_report") return "approved the report";
      if (kind === "close_spike") return "closed the spike";
      if (kind === "confirm_repos") return "confirmed the repositories";
      return "accepted it";
    }
    return "resolved a request";
  },
  loading: "Loading…",
  loadFailed: (reason: string) => `Couldn't load connected assistants: ${reason}`,
  tryAgain: "Try again",
  emptyTitle: "No assistants connected",
  emptyBody: "Add Swarm as a connector in Claude, Grok or Muse, then sign in here when it asks.",
  assistants: "Assistants",
  tokens: "Access tokens",
  tokensHint: "For tools that can't sign in. Make one on this Mac with",
  tokensCommand: "swarm auth tokens create",
  change: "Change",
  revoke: "Revoke",
  changeFor: (name: string) => `Change permissions for ${name}`,
  revokeFor: (name: string) => `Revoke ${name}`,
  revoking: "Revoking…",
  connected: (age: string) => `Connected ${age}`,
  created: (age: string) => `Created ${age}`,
  lastUsed: (age: string) => `Last used ${age}`,
  neverUsed: "Never used",
  expiresIn: (span: string) => `Expires in ${span}`,
  expiredAgo: (age: string) => `Expired ${age}`,
  changesApply: (name: string) =>
    `Changes apply from ${name}'s next request. Anything it already did stays as it is.`,
  cancel: "Cancel",
  save: "Save",
  saving: "Saving…",
  saveFailed: (reason: string) => `Couldn't save: ${reason}`,
  saved: (name: string) => `${name}'s permissions changed`,
  revokeTitle: (name: string) => `Revoke ${name}?`,
  revokeAssistantBody: (name: string) =>
    `${name} loses access to Swarm right away. What it already did stays on the board. To use it again, connect it again from ${name}.`,
  revokeTokenBody:
    "Anything using this token stops working right away. What it already did stays on the board.",
  revoked: (name: string) => `${name} revoked`,
};

/** The assistant sign-in and consent screens (/oauth/authorize). */
export const A = {
  loading: "Loading…",
  signInTail: " wants to connect to Swarm. Sign in to continue.",
  ranOutTitle: "Your sign-in ran out",
  ranOutBody: (client: string) =>
    `Sign in again to finish connecting ${client}. The permissions you picked are kept.`,
  connectTitle: (client: string) => `Connect ${client} to Swarm`,
  connectBody: (client: string) =>
    `${client} will work on your board as an assistant. Everything it does is labelled with its name.`,
  returnTo: "After you choose, you go back to",
  hostThisComputer: "(an app on this computer)",
  hostYourDevice: "(an app on your device)",
  canDo: (client: string) => `What ${client} can do`,
  footnote: (client: string) =>
    `With Write and Control, ${client} can create and start work from what it reads. Nothing is merged without your answer unless you tick Approve.`,
  signedInAs: (email: string) => `Signed in as ${email}`,
  deny: "Deny",
  allow: "Allow",
  connecting: "Connecting…",
  couldntConnect: (client: string) => `Couldn't connect ${client}`,
  offline: "Swarm is offline. Try again when your Mac is back.",
  offlineTitle: "Can't reach Swarm",
  unusableTitle: "This link can't be used",
  badRedirectBody:
    "It would send you to an address the assistant didn't register, so Swarm stopped it. Nothing was connected.",
  badRedirectHint:
    "Start connecting again from the assistant. If this keeps happening, remove Swarm from it and add it again.",
  badClientBody:
    "Swarm doesn't recognise the assistant that sent you here, or the link is out of date. Nothing was connected.",
  badClientHint: "Start connecting again from the assistant.",
  openBoard: "Open the board",
  deniedTitle: (client: string) => `${client} wasn't connected`,
  deniedBody: (client: string) => `${client} can't use your board. You can close this page.`,
  connectedTitle: (client: string) => `${client} is connected`,
  connectedBody: (client: string) => `You can return to ${client}.`,
  connectedHint:
    "To change what it can do or revoke it, open the board, then Account menu → Connected assistants.",
  backTo: (client: string) => `Back to ${client}`,
  scopes: {
    read: {
      name: "Read",
      line: "See items, agents, requests, artifacts, notifications and settings.",
    },
    write: {
      name: "Write",
      line: "Create, edit and move items, and change their dependencies. It can't start work.",
    },
    control: {
      name: "Control",
      line: "Start work and spikes, pause, resume or cancel agents, and answer their questions.",
    },
    approve: {
      name: "Approve",
      line: "Approve or send back specs, plans and reports, choose how finished work is merged, and close spikes.",
      warning:
        "Leave this off unless you trust everything it reads. A misleading email could get work approved or merged.",
    },
    admin: {
      name: "Admin",
      line: "Change settings and agent instructions, add repos, and read what agents print in their terminals.",
      warning: "Terminal output can include passwords and keys. Leave this off unless you need it.",
    },
  },
} as const;
