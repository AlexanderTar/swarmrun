package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

const mcpStoreUsage = `Usage:
  swarm mcp list
  swarm mcp add NAME --url URL [--transport http|sse] [--header K=V|K ...]
  swarm mcp add NAME [--env K=V|K ...] -- COMMAND [ARGS...]
  swarm mcp add-json NAME JSON|-
  swarm mcp remove|enable|disable NAME
Flags go before the subcommand: swarm mcp --home DIR list.
Arguments show up in ps: pass secrets as "--env K" or "--header K" (taken from your environment) or put add-json's JSON on stdin ("-").
`

// listFlag collects a repeatable flag.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// cmdMCPStore is `swarm mcp list|add|add-json|remove|enable|disable`, the
// shared MCP server list under <home>/mcp. It never prints a secret value.
func cmdMCPStore(args []string, home string, stdin io.Reader, stdout, stderr io.Writer) int {
	usage := func() int { fmt.Fprint(stderr, mcpStoreUsage); return 2 }
	st := mcpshare.Open(home)
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return mcpList(st, stdout, stderr)
	case "add":
		if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
			return usage()
		}
		sv, code := mcpAddFromFlags(rest[0], rest[1:], stderr)
		if code != 0 {
			return code
		}
		return mcpAdd(st, home, sv, stdout, stderr)
	case "add-json":
		if len(rest) != 2 {
			return usage()
		}
		raw := rest[1]
		if raw == "-" {
			b, err := io.ReadAll(stdin)
			if err != nil {
				return fail(stderr, err)
			}
			raw = string(b)
		}
		sv, err := serverFromJSON(rest[0], raw)
		if err != nil {
			return fail(stderr, err)
		}
		return mcpAdd(st, home, sv, stdout, stderr)
	case "remove", "enable", "disable":
		if len(rest) != 1 {
			return usage()
		}
		var err error
		switch sub {
		case "remove":
			err = st.Remove(rest[0])
		default:
			err = st.SetEnabled(rest[0], sub == "enable")
		}
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s: %s\n", rest[0], map[string]string{"remove": "removed", "enable": "enabled", "disable": "disabled"}[sub])
		return 0
	}
	return usage()
}

// mcpAdd stores sv. Inside an agent session (SWARM_SESSION) the daemon decides
// first: a worker's server becomes an offer the user approves, and only a
// top-level orchestrator's add (offered false) is stored here. A terminal has no
// session and stores directly. Inside a session the daemon must be reachable,
// for a top-level orchestrator too: the CLI cannot tell a worker from an
// orchestrator without asking, and falling back to storing would let a worker
// skip the offer. SWARM_SESSION is a policy guard, not a security boundary: a
// worker that unsets it can still store, as it can edit the store's files.
func mcpAdd(st *mcpshare.Store, home string, sv mcpshare.Server, stdout, stderr io.Writer) int {
	if os.Getenv("SWARM_SESSION") != "" {
		c, err := newClient(home, defaultURL())
		if err != nil {
			return fail(stderr, err)
		}
		var out struct {
			Offered bool `json:"offered"`
		}
		if err := c.do("POST", "/api/mcp/offers", sv, &out); err != nil {
			return fail(stderr, err)
		}
		if out.Offered {
			fmt.Fprintf(stdout, "%s: offered to the user; it is shared once they approve it\n", sv.Name)
			return 0
		}
	}
	return mcpPut(st, sv, stdout, stderr)
}

func mcpPut(st *mcpshare.Store, sv mcpshare.Server, stdout, stderr io.Writer) int {
	if err := st.PutNew(sv); errors.Is(err, mcpshare.ErrExists) {
		return fail(stderr, fmt.Errorf("%s already exists; swarm mcp remove %s first", sv.Name, sv.Name))
	} else if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "%s: added\n", sv.Name)
	return 0
}

func mcpList(st *mcpshare.Store, stdout, stderr io.Writer) int {
	list, err := st.List()
	if err != nil {
		return fail(stderr, err)
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "No shared MCP servers. Add one with swarm mcp add.")
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tTRANSPORT\tSTATE\tSOURCE\tTARGET")
	for _, sv := range list {
		state := "enabled"
		if !sv.Enabled {
			state = "disabled"
		}
		src := sv.Source.Kind
		if sv.Source.Agent != "" {
			src += ":" + sv.Source.Agent
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", sv.Name, sv.Transport, state, src, mcpTarget(sv))
	}
	tw.Flush()
	return 0
}

// mcpTarget is what list shows for where a server runs: the command alone
// (arguments often carry tokens), or scheme and host of the URL: userinfo,
// path and query can all carry tokens.
func mcpTarget(sv mcpshare.Server) string {
	if sv.Transport == "stdio" {
		return sv.Command
	}
	u, err := url.Parse(sv.URL)
	if err != nil || u.Host == "" {
		return "(url)"
	}
	return u.Scheme + "://" + u.Host
}

func mcpAddFromFlags(name string, args []string, stderr io.Writer) (mcpshare.Server, int) {
	fs := flag.NewFlagSet("swarm mcp add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	u := fs.String("url", "", "server URL (http or sse)")
	transport := fs.String("transport", "", "http (default for --url) or sse")
	var headers, envs listFlag
	fs.Var(&headers, "header", "K=V or K (taken from the environment); repeatable")
	fs.Var(&envs, "env", "K=V or K (taken from the environment); repeatable")
	if code, done := parse(fs, args); done {
		return mcpshare.Server{}, max(code, 2)
	}
	sv := mcpshare.Server{Name: name, Enabled: true, Source: mcpshare.Source{Kind: "cli"}}
	cmd := fs.Args()
	switch {
	case *u != "" && len(cmd) > 0, *u == "" && len(cmd) == 0:
		fmt.Fprint(stderr, "swarm mcp add needs either --url or -- COMMAND, not both and not neither.\n"+mcpStoreUsage)
		return sv, 2
	case *u != "":
		sv.URL, sv.Transport = *u, cmp.Or(*transport, "http")
		if len(envs) > 0 {
			fmt.Fprintln(stderr, "--env is for a command server; use --header with --url.")
			return sv, 2
		}
	default:
		sv.Transport, sv.Command, sv.Args = "stdio", cmd[0], cmd[1:]
		if len(headers) > 0 || *transport != "" {
			fmt.Fprintln(stderr, "--header and --transport are for --url servers.")
			return sv, 2
		}
	}
	var err error
	if sv.Headers, err = kvPairs(headers, true); err == nil {
		sv.Env, err = kvPairs(envs, true)
	}
	if err != nil {
		fmt.Fprintln(stderr, "swarm:", err)
		return sv, 2
	}
	return sv, 0
}

// kvPairs parses K=V items; with fromEnv an item without "=" takes the
// value of that variable from this process's environment.
func kvPairs(items []string, fromEnv bool) (map[string]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	m := make(map[string]string, len(items))
	for _, it := range items {
		k, v, ok := strings.Cut(it, "=")
		if k == "" {
			return nil, fmt.Errorf("%q is not K=V", it)
		}
		if !ok {
			if !fromEnv {
				return nil, fmt.Errorf("%q is not K=V", it)
			}
			if v, ok = os.LookupEnv(k); !ok {
				return nil, fmt.Errorf("%s is not set in the environment", k)
			}
		}
		m[k] = v
	}
	return m, nil
}

// serverFromJSON reads the object `claude mcp add-json` takes: type or
// transport, url (or serverUrl), headers, command, args, env.
func serverFromJSON(name, raw string) (mcpshare.Server, error) {
	var j struct {
		Type      string            `json:"type"`
		Transport string            `json:"transport"`
		URL       string            `json:"url"`
		ServerURL string            `json:"serverUrl"`
		Headers   map[string]string `json:"headers"`
		Command   string            `json:"command"`
		Args      []string          `json:"args"`
		Env       map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		return mcpshare.Server{}, fmt.Errorf("the JSON is not valid: %w", err)
	}
	sv := mcpshare.Server{Name: name, Enabled: true, Source: mcpshare.Source{Kind: "cli"},
		URL: cmp.Or(j.URL, j.ServerURL), Headers: j.Headers, Command: j.Command, Args: j.Args, Env: j.Env}
	switch t := strings.ToLower(cmp.Or(j.Type, j.Transport)); t {
	case "stdio", "http", "sse":
		sv.Transport = t
	case "streamable-http", "streamable_http":
		sv.Transport = "http"
	case "":
		sv.Transport = "stdio"
		if sv.URL != "" {
			sv.Transport = "http"
		}
	default:
		return sv, fmt.Errorf("type %q is not stdio, http or sse", t)
	}
	return sv, nil
}
