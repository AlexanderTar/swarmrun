package mcpshare

import (
	"errors"
	"reflect"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/kinds"
)

// What Render writes for a kind, FromNative reads back: the add an agent makes
// in its own config becomes the same neutral server the store would have held.
func TestFromNativeReadsBackWhatRenderWrites(t *testing.T) {
	st := Open(t.TempDir())
	stdio := Server{Name: "files", Transport: "stdio", Command: "npx", Args: []string{"-y", "pkg"},
		Env: map[string]string{"LOG_LEVEL": "debug", "API_TOKEN": "tok-1"}, Enabled: true}
	remote := Server{Name: "granola", Transport: "http", URL: "https://mcp.example.com/mcp",
		Headers: map[string]string{"Authorization": "Bearer abc"}, Enabled: true}
	for _, sv := range []Server{stdio, remote} {
		if err := st.Put(sv); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range kinds.AgentKinds {
		t.Run(string(kind), func(t *testing.T) {
			rendered, err := st.Render(kind)
			if err != nil {
				t.Fatal(err)
			}
			if len(rendered) != 2 {
				t.Fatalf("rendered %d servers, want 2", len(rendered))
			}
			for _, e := range rendered {
				got, err := FromNative(kind, e.Name, e.Config)
				if err != nil {
					t.Fatalf("%s: %v", e.Name, err)
				}
				want := stdio
				if e.Name == "granola" {
					want = remote
				}
				want.Source = Source{} // the caller sets where the add came from
				got.Source = Source{}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s read back as\n %+v\nwant\n %+v", e.Name, got, want)
				}
			}
		})
	}
}

func TestFromNativeKeepsAnSSEServerOnTheKindsThatHaveOne(t *testing.T) {
	st := Open(t.TempDir())
	sv := Server{Name: "legacy", Transport: "sse", URL: "https://x.example.com/sse", Enabled: true}
	if err := st.Put(sv); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []kinds.AgentKind{kinds.Claude, kinds.Cursor} {
		rendered, _ := st.Render(kind)
		got, err := FromNative(kind, "legacy", rendered[0].Config)
		if err != nil || got.Transport != "sse" || got.URL != sv.URL {
			t.Errorf("%s: got %+v, %v; want the sse server back", kind, got, err)
		}
	}
}

func TestFromNativeRefusesAnEntryWithNothingToRun(t *testing.T) {
	for _, cfg := range []map[string]any{{}, {"env": map[string]any{"A": "b"}}, {"enabled": false, "command": "x"}} {
		if _, err := FromNative(kinds.Grok, "empty", cfg); !errors.Is(err, ErrInvalid) {
			t.Errorf("FromNative(%v) error = %v, want ErrInvalid", cfg, err)
		}
	}
}
