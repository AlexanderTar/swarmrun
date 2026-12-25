package hook

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// BUG-190: Claude's AskUserQuestion takes at most 4 options. A finish prompt stored before the cap of 3 agent
// options carries 4 of them plus "Request changes"; the rewritten question must still fit, leaving the
// free-text "Other" Claude adds to carry a request for changes.
func TestRewriteClaudeQuestionFitsClaudeOptionLimit(t *testing.T) {
	t.Parallel()
	stored := runtime.NativePrompt{Header: "Finish", Question: "Finish BUG-1?",
		Options:      []string{"Squash PR", "Merge PR", "Keep branch", "Local merge", "Request changes"},
		Descriptions: []string{"a", "b", "c", "d", "Say what to change"}}
	asked := json.RawMessage(`{"questions":[{"question":"Finish BUG-1?","header":"Finish","multiSelect":false,` +
		`"options":[{"label":"Approve","description":""},{"label":"Request changes","description":""}]}]}`)

	for name, c := range map[string]struct {
		np   runtime.NativePrompt
		want []string
	}{
		"stored five options": {stored, []string{"Squash PR", "Merge PR", "Keep branch", "Local merge"}},
		"three options keep Request changes": {runtime.NativePrompt{Header: "Finish", Question: "Finish BUG-1?",
			Options: []string{"Squash PR", "Merge PR", "Keep branch", "Request changes"}},
			[]string{"Squash PR", "Merge PR", "Keep branch", "Request changes"}},
	} {
		t.Run(name, func(t *testing.T) {
			out, changed := rewriteClaudeQuestion(asked, c.np)
			if !changed {
				t.Fatal("question not rewritten")
			}
			var got struct {
				Questions []struct {
					Options []struct {
						Label string `json:"label"`
					} `json:"options"`
				} `json:"questions"`
			}
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			var labels []string
			for _, o := range got.Questions[0].Options {
				labels = append(labels, o.Label)
			}
			if !slices.Equal(labels, c.want) {
				t.Fatalf("options = %q, want %q", labels, c.want)
			}
		})
	}
}
