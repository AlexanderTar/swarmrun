package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const fakePAT = "swpat_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

const createdGrant = `{"grant":{"id":"gnt_1","name":"ci","kind":"pat","scopes":["read","write","control"],"created_at":1796299200000,"expires_at":1804075200000},"token":"` + fakePAT + `"}`

// runTokens runs `swarm auth tokens <sub> ...`; flags come before any id because flag parsing stops at it.
func runTokens(t *testing.T, srvURL, home string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	full := append([]string{"auth", "tokens", args[0], "--home", home, "--url", srvURL}, args[1:]...)
	code := runWithStdin(full, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestAuthTokensCreateSendsTheRequestAndPrintsTheTokenOnce(t *testing.T) {
	srv, got, home := stubDaemon(t, map[string]string{"POST /api/auth/grants": createdGrant})
	defer srv.Close()
	code, out, errOut := runTokens(t, srv.URL, home, "create", "--name", "ci")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	if strings.Count(out, fakePAT) != 1 || strings.Contains(errOut, fakePAT) {
		t.Fatalf("the token must be printed exactly once on stdout:\n%s\n%s", out, errOut)
	}
	var body struct {
		Name       string   `json:"name"`
		Scopes     []string `json:"scopes"`
		TTLSeconds int64    `json:"ttl_seconds"`
	}
	if err := json.Unmarshal([]byte((*got)[0].body), &body); err != nil {
		t.Fatal(err)
	}
	if (*got)[0].method != "POST" || body.Name != "ci" || strings.Join(body.Scopes, ",") != "read,write,control" || body.TTLSeconds != 90*86400 {
		t.Fatalf("request %+v body %+v; want defaults: read,write,control and 90 days", (*got)[0], body)
	}
}

func TestAuthTokensCreateParsesScopesAndExpiry(t *testing.T) {
	for _, c := range []struct {
		expires string
		want    int64
	}{{"30d", 30 * 86400}, {"1y", 365 * 86400}, {"12h", 12 * 3600}} {
		srv, got, home := stubDaemon(t, map[string]string{"POST /api/auth/grants": createdGrant})
		code, out, errOut := runTokens(t, srv.URL, home, "create", "--name", "ci", "--scopes", "write,approve", "--expires", c.expires)
		srv.Close()
		if code != 0 {
			t.Fatalf("--expires %s: exit %d %s %s", c.expires, code, out, errOut)
		}
		var body struct {
			Scopes     []string `json:"scopes"`
			TTLSeconds int64    `json:"ttl_seconds"`
		}
		json.Unmarshal([]byte((*got)[0].body), &body)
		if body.TTLSeconds != c.want || strings.Join(body.Scopes, ",") != "write,approve" {
			t.Fatalf("--expires %s sent %+v, want %d seconds and write,approve", c.expires, body, c.want)
		}
	}
}

func TestAuthTokensCreateRefusesBadInputWithoutCallingTheDaemon(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no name", []string{"create"}, "--name"},
		{"over a year", []string{"create", "--name", "x", "--expires", "366d"}, "1 year"},
		{"not a duration", []string{"create", "--name", "x", "--expires", "soon"}, "--expires"},
		{"zero", []string{"create", "--name", "x", "--expires", "0d"}, "--expires"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, got, home := stubDaemon(t, map[string]string{"POST /api/auth/grants": createdGrant})
			defer srv.Close()
			code, out, errOut := runTokens(t, srv.URL, home, c.args...)
			if code == 0 || !strings.Contains(errOut, c.want) || strings.Contains(out+errOut, fakePAT) {
				t.Fatalf("exit %d stdout %q stderr %q; want failure mentioning %q", code, out, errOut, c.want)
			}
			if len(*got) != 0 {
				t.Fatalf("nothing may reach the daemon, got %+v", *got)
			}
		})
	}
}

func TestAuthTokensCreateShowsTheDaemonsRefusal(t *testing.T) {
	srv, _, home := stubDaemon(t, nil)
	defer srv.Close()
	code, out, errOut := runTokens(t, srv.URL, home, "create", "--name", "ci")
	if code != 1 || !strings.Contains(errOut, "Unknown API route.") || strings.Contains(out, "swpat_") {
		t.Fatalf("exit %d out %q err %q", code, out, errOut)
	}
}

func TestAuthTokensListShowsEachGrant(t *testing.T) {
	srv, got, home := stubDaemon(t, map[string]string{"GET /api/auth/grants": `{"grants":[
		{"id":"gnt_1","name":"ci","kind":"pat","scopes":["read","write"],"created_at":1796299200000,"last_used_at":null,"expires_at":1804075200000,"last_redirect_host":""},
		{"id":"gnt_2","name":"Muse","kind":"oauth","client_name":"Muse","scopes":["read","write","control"],"created_at":1796299200000,"last_used_at":1796385600000,"expires_at":null,"last_redirect_host":"muse.example.com"}]}`})
	defer srv.Close()
	code, out, errOut := runTokens(t, srv.URL, home, "list")
	if code != 0 || (*got)[0].method != "GET" {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	for _, want := range []string{"gnt_1", "ci", "pat", "read,write", "gnt_2", "Muse", "oauth", "muse.example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("list output lacks %q:\n%s", want, out)
		}
	}
	srv2, _, home2 := stubDaemon(t, map[string]string{"GET /api/auth/grants": `{"grants":[]}`})
	defer srv2.Close()
	if code, out, _ := runTokens(t, srv2.URL, home2, "list"); code != 0 || !strings.Contains(out, "No connected assistants or tokens") {
		t.Fatalf("empty list: exit %d %q", code, out)
	}
}

func TestAuthTokensRevoke(t *testing.T) {
	srv, got, home := stubDaemon(t, map[string]string{"DELETE /api/auth/grants/gnt_1": ``, "DELETE /api/auth/grants/a/b": ``})
	defer srv.Close()
	code, out, errOut := runTokens(t, srv.URL, home, "revoke", "gnt_1")
	if code != 0 || (*got)[0].method != "DELETE" || (*got)[0].path != "/api/auth/grants/gnt_1" || !strings.Contains(out, "gnt_1") {
		t.Fatalf("exit %d out %q err %q req %+v", code, out, errOut, *got)
	}
	// an id is one path segment: a "/" in it must not reach another route
	if code, _, errOut = runTokens(t, srv.URL, home, "revoke", "a/b"); code != 0 || (*got)[1].path != "/api/auth/grants/a%2Fb" {
		t.Fatalf("id with a slash: exit %d err %q, requested %q", code, errOut, (*got)[1].path)
	}
	code, _, errOut = runTokens(t, srv.URL, home, "revoke", "gnt_9")
	if code != 1 || !strings.Contains(errOut, "Unknown API route.") {
		t.Fatalf("unknown id: exit %d err %q", code, errOut)
	}
	n := len(*got)
	if code, _, errOut = runTokens(t, srv.URL, home, "revoke"); code != 2 || !strings.Contains(errOut, "usage") || len(*got) != n {
		t.Fatalf("no id: exit %d err %q, requests %d -> %d", code, errOut, n, len(*got))
	}
}

func TestAuthTokensUsage(t *testing.T) {
	for _, args := range [][]string{{"auth", "tokens"}, {"auth", "tokens", "bogus"}} {
		var out, errOut bytes.Buffer
		code := runWithStdin(args, strings.NewReader(""), &out, &errOut)
		if code != 2 || !strings.Contains(errOut.String(), "swarm auth tokens create|list|revoke") {
			t.Errorf("%v: exit %d stderr %q", args, code, errOut.String())
		}
	}
}
