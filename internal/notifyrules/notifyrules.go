// Package notifyrules holds the §17.5 notification table as plain data,
// leaf-only (it imports nothing), so internal/runtime's own test suite can
// validate the Args it builds against the real template a kind renders
// with — internal/notify imports internal/runtime (for NotifyInput), so
// runtime's tests can never import notify itself without a cycle. Moving
// only the data here, not the render logic, mirrors internal/kinds' own
// reason for existing (see its doc comment).
package notifyrules

import "regexp"

// Rule is one §17.5 row: a notification level, title, body template and the
// menubar category it groups under.
type Rule struct {
	Level, Title, Body, Category string
}

// Rules is the literal §17.5 table. item.created.bug is an internal lookup
// key only (a different title for a bug root); Raise writes "item.created"
// into the kind column and the SSE payload either way, because §17.5 and the
// menubar's category map know one kind.
var Rules = map[string]Rule{
	"agent.accepted":          {"info", "Task accepted", "{name} started {KEY}: {title}.", "swarm.info"},
	"item.completed":          {"info", "Task completed", "{KEY}: {title} is complete.", "swarm.info"},
	"item.created":            {"info", "Epic ready", "{SPIKE-KEY} produced {ROOT-KEY}: {title}. Start an orchestrator when you're ready.", "swarm.item"},
	"item.created.bug":        {"info", "Bug ready", "{SPIKE-KEY} produced {ROOT-KEY}: {title}. Start an orchestrator when you're ready.", "swarm.item"},
	"item.created.chore":      {"info", "Chore ready", "{SPIKE-KEY} produced {ROOT-KEY}: {title}. Start an orchestrator when you're ready.", "swarm.item"},
	"item.created.spike":      {"info", "Spike ready", "{SPIKE-KEY} produced {ROOT-KEY}: {title}. Start an orchestrator when you're ready.", "swarm.item"},
	"agent.queued":            {"info", "Agent queued", "{name} starts when an agent slot becomes available.", "swarm.info"},
	"agent.paused":            {"attention", "Agent paused", "{name} is paused on {KEY}.", "swarm.agent"},
	"agent.interrupted":       {"attention", "Agent stopped", "{name} stopped before {KEY} finished.", "swarm.agent"},
	"agent.capacity_paused":   {"info", "Agent paused", "{name} paused to fit the agent limit. It resumes when a slot frees.", "swarm.info"},
	"agent.urgent_interrupt":  {"info", "Agent interrupted", "{name} was interrupted mid-turn to read a {action} request on {KEY}.", "swarm.info"},
	"agent.retried":           {"info", "Agent retrying", "{name} started attempt {N} on {KEY}.", "swarm.info"},
	"agent.failed":            {"attention", "Agent failed", "{name} couldn't finish {KEY}. Review the error.", "swarm.agent"},
	"agent.crashed":           {"attention", "Agent crashed", "{name} exited unexpectedly on {KEY}.", "swarm.agent"},
	"agent.stale":             {"attention", "No recent activity", "{name} has been quiet for 30 minutes on {KEY}.", "swarm.agent"},
	"agent.no_ack":            {"attention", "No response from agent", "{name} hasn't checkpointed in 2 minutes on {KEY}.", "swarm.agent"},
	"agent.mcp_down":          {"attention", "Agent can't reach Swarm", "{name}'s Swarm tools never connected on {KEY}. Retry it.", "swarm.agent"},
	"agent.message_unacked":   {"attention", "Message unacknowledged", "{name} hasn't acknowledged a {kind} message on {KEY} after 3 deliveries.", "swarm.agent"},
	"agent.no_recipient":      {"attention", "Message undelivered", "{name} has no live session on {KEY}; a message to it was never delivered.", "swarm.agent"},
	"agent.undeliverable":     {"attention", "Couldn't deliver messages", "{name} hasn't picked up {N} message(s).", "swarm.agent"},
	"agent.preflight_failed":  {"attention", "Couldn't start agent", "{reason}", "swarm.info"},
	"agent.fallback_used":     {"info", "Fallback agent used", "{name} switched to {agent} because {from} is out of usage.", "swarm.info"},
	"workflow.escalated":      {"attention", "Workflow needs a decision", "{KEY}: workflow needs a decision — {reason}", "swarm.agent"},
	"worktree.retained":       {"attention", "Worktree kept", "The worktree for {ROOT-KEY} has {detail} and was kept.", "swarm.info"},
	"tmux.unknown":            {"attention", "Unknown tmux session", "{name} is running but Swarm has no record of it.", "swarm.info"},
	"tmux.unreachable":        {"attention", "Can't reach tmux", "Swarm lost its tmux server while {N} agent(s) were running. It leaves them alone until the server answers again.", "swarm.info"},
	"request.confirm_repos":   {"action", "Confirm repositories", "{KEY}: {name} proposes {N} repositories{expansion}.", "swarm.approval"},
	"request.close_spike":     {"action", "Close spike?", "{KEY}: {name} found nothing to build ({resolution}).", "swarm.approval"},
	"request.question":        {"action", "Answer needed", "{KEY}: {prompt}", "swarm.question"},
	"request.prompt":          {"action", "Approval needed", "{KEY}: {name} is waiting on approval: {prompt}", "swarm.question"},
	"request.blocker":         {"action", "Blocker reported", "{KEY}: {name} is blocked: {prompt}", "swarm.question"},
	"request.approve_section": {"action", "Section approval needed", `{KEY}: Review "{section}".`, "swarm.approval"},
	"request.approve_plan":    {"action", "Plan approval needed", "{KEY}: Review the proposed implementation plan.", "swarm.approval"},
	"request.approve_report":  {"action", "Report approval needed", "{KEY}: Review the root cause and fix plan.", "swarm.approval"},
	"request.accept_epic":     {"action", "Finish {KEY}?", "{KEY}: {summary}", "swarm.approval"},
	"request.accept_fix":      {"action", "Finish {KEY}?", "{KEY}: {summary}", "swarm.approval"},
	"pr.checks_failed":        {"attention", "PR checks failed", "{KEY}: {repo} #{N} — {checks}", "swarm.agent"},
	"swarm.update_ready":      {"action", "Swarm update ready", "{subject} is on origin/main. Approve it in Needs you to install it.", "swarm.approval"},
	"swarm.update_failed":     {"attention", "Swarm update failed", "{detail}", "swarm.info"},
	"mcp.shared":              {"info", "MCP server shared", "{name} added {server}. Every agent can use it from its next launch.", "swarm.info"},
	"mcp.offered":             {"action", "Share an MCP server?", "{name} added {server}. Approve it in Needs you to share it with every agent.", "swarm.approval"},
	"item.merged":             {"info", "{KEY} done", "{summary}", "swarm.info"},
	// Added by CHORE-171 (orchestrator final note): the first daemon nudge
	// to an idle orchestrator on a Done root raises this once.
	"agent.final_note": {"attention", "Final note needed", "{name} finished {KEY} but hasn't written its final completed note.", "swarm.agent"},
	// SPIKE-101: a hosted assistant resolved a request. The user sees which assistant did it and
	// the words it quoted as theirs. {subject} is "the plan", "the report", "the section" and so on.
	"request.assistant_approved":          {"attention", "Approved by {client}", "{KEY}: {client} approved {subject}: “{comment}”", "swarm.approval"},
	"request.assistant_changes_requested": {"attention", "Sent back by {client}", "{KEY}: {client} sent back {subject}: “{comment}”", "swarm.approval"},
	"request.assistant_answered":          {"attention", "Answered by {client}", "{KEY}: {client} answered: “{comment}”", "swarm.question"},
	"request.assistant_closed":            {"attention", "Closed by {client}", "{KEY}: {client} closed the spike.", "swarm.approval"},
}

// placeholderRe finds every {name} in a template.
var placeholderRe = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9 _-]*)\}`)

// Placeholders lists the distinct {name} tokens in tmpl, in first-seen order.
func Placeholders(tmpl string) []string {
	ms := placeholderRe.FindAllStringSubmatch(tmpl, -1)
	out := make([]string, 0, len(ms))
	seen := map[string]bool{}
	for _, m := range ms {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}
