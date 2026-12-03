package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MaxItemBytes caps swarm_item_get's answer.
const MaxItemBytes = 64 << 10

// ItemGetIn is swarm_item_get's arguments.
type ItemGetIn struct {
	Key string `json:"key" jsonschema:"the item key, such as TASK-12"`
}

// ItemGetOut is the item and what hangs off it. Truncated is true, and Note
// says what was left out, when the answer would have passed MaxItemBytes.
type ItemGetOut struct {
	Item        map[string]any   `json:"item"`
	Children    []map[string]any `json:"children"`
	Agents      []map[string]any `json:"agents"`
	Checkpoints []map[string]any `json:"latest_checkpoints"`
	Requests    []map[string]any `json:"requests"`
	Truncated   bool             `json:"truncated"`
	Note        string           `json:"note,omitempty"`
}

// pick keeps only the named keys of a JSON object.
func pick(raw json.RawMessage, keys ...string) map[string]any {
	var all map[string]any
	_ = json.Unmarshal(raw, &all)
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := all[k]; ok {
			out[k] = v
		}
	}
	return out
}

func pickAll(raws []json.RawMessage, keys ...string) []map[string]any {
	out := make([]map[string]any, 0, len(raws))
	for _, r := range raws {
		out = append(out, pick(r, keys...))
	}
	return out
}

func (d *Dispatcher) itemGet(p Principal) mcp.ToolHandlerFor[ItemGetIn, ItemGetOut] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ItemGetIn) (*mcp.CallToolResult, ItemGetOut, error) {
		if in.Key == "" {
			return nil, ItemGetOut{}, errors.New("key is required.")
		}
		path := "/api/items/" + url.PathEscape(in.Key)
		body, err := d.get(ctx, p, path, nil)
		if err != nil {
			return nil, ItemGetOut{}, err
		}
		var detail struct {
			Item     json.RawMessage   `json:"item"`
			Children []json.RawMessage `json:"children"`
			Agents   []json.RawMessage `json:"agents"`
			Requests []json.RawMessage `json:"requests"`
		}
		if err := json.Unmarshal(body, &detail); err != nil {
			return nil, ItemGetOut{}, errors.New("The board's item answer could not be read.")
		}
		out := ItemGetOut{
			Item: pick(detail.Item, "key", "type", "title", "brief", "acceptance", "status", "priority", "revision",
				"parent_key", "root_key", "spike_intent", "resolved_by", "created_at", "updated_at"),
			Children: pickAll(detail.Children, "key", "type", "title", "status", "priority"),
			Requests: pickAll(detail.Requests, "id", "kind", "agent_name", "prompt", "state", "artifact_id", "section_id", "created_at"),
		}
		for _, a := range detail.Agents {
			var state struct{ State string }
			if json.Unmarshal(a, &state) == nil && (state.State == "finished" || state.State == "acknowledged") {
				continue // only live agents
			}
			out.Agents = append(out.Agents, pick(a, "name", "role", "kind", "model", "state", "step"))
		}
		if len(out.Agents) > 0 { // checkpoints only matter while someone works on the item
			cps, err := d.get(ctx, p, path+"/checkpoints", url.Values{"limit": {"100"}})
			if err != nil {
				return nil, ItemGetOut{}, err
			}
			var all []json.RawMessage
			_ = json.Unmarshal(cps, &all) // newest first
			seen := map[string]bool{}
			for _, c := range all {
				var who struct {
					AgentName *string `json:"agent_name"`
				}
				if json.Unmarshal(c, &who) != nil || who.AgentName == nil || seen[*who.AgentName] {
					continue
				}
				seen[*who.AgentName] = true
				out.Checkpoints = append(out.Checkpoints, pick(c, "id", "agent_name", "kind", "summary", "next", "blockers", "created_at"))
			}
		}
		out.Agents, out.Checkpoints = nonNil(out.Agents), nonNil(out.Checkpoints)
		out.cap()
		return nil, out, nil
	}
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// size is what the answer weighs on the wire.
func (o ItemGetOut) size() int {
	b, _ := json.Marshal(o)
	return len(b)
}

// cap trims the answer to MaxItemBytes. Children go first (the long tail of a
// big epic), then requests, checkpoints and agents, each by halves.
func (o *ItemGetOut) cap() {
	if o.size() <= MaxItemBytes {
		return
	}
	o.Truncated = true
	var notes []string
	for _, l := range []struct {
		name string
		list *[]map[string]any
	}{{"children", &o.Children}, {"requests", &o.Requests}, {"checkpoints", &o.Checkpoints}, {"agents", &o.Agents}} {
		before := len(*l.list)
		for o.size() > MaxItemBytes && len(*l.list) > 0 {
			*l.list = (*l.list)[:len(*l.list)/2]
		}
		if len(*l.list) < before {
			notes = append(notes, fmt.Sprintf("%d of %d %s", len(*l.list), before, l.name))
		}
		if o.size() <= MaxItemBytes {
			break
		}
	}
	o.Note = "Cut short to stay under 64 KB: showing " + strings.Join(notes, ", ") +
		". Use swarm_items_list with root to page through the rest."
}
