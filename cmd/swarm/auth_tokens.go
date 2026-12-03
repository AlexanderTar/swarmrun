package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

const tokensUsage = "usage: swarm auth tokens create|list|revoke\n"

// authTokens manages connected assistants and personal access tokens through the daemon.
func authTokens(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, tokensUsage)
		return 2
	}
	switch args[0] {
	case "create":
		return tokensCreate(args[1:], stdout, stderr)
	case "list":
		return tokensList(args[1:], stdout, stderr)
	case "revoke":
		return tokensRevoke(args[1:], stdout, stderr)
	}
	fmt.Fprint(stderr, tokensUsage)
	return 2
}

// parseExpiry reads 12h, 90d or 1y (a year is 365 days) and holds it to the PAT limits.
func parseExpiry(s string) (time.Duration, error) {
	bad := errors.New("--expires must look like 12h, 90d or 1y")
	if len(s) < 2 {
		return 0, bad
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	unit := map[byte]time.Duration{'h': time.Hour, 'd': 24 * time.Hour, 'y': 365 * 24 * time.Hour}[s[len(s)-1]]
	if err != nil || n <= 0 || unit == 0 {
		return 0, bad
	}
	if n > int(oauth.MaxPATTTL/unit) {
		return 0, errors.New("--expires can't be more than 1 year")
	}
	return time.Duration(n) * unit, nil
}

type grantRow struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	ClientName       string   `json:"client_name"`
	Scopes           []string `json:"scopes"`
	LastUsedAt       *int64   `json:"last_used_at"`
	ExpiresAt        *int64   `json:"expires_at"`
	LastRedirectHost string   `json:"last_redirect_host"`
}

func day(ms *int64, none string) string {
	if ms == nil {
		return none
	}
	return time.UnixMilli(*ms).Local().Format("2006-01-02")
}

func tokensCreate(args []string, stdout, stderr io.Writer) int {
	var name, scopes, expires string
	c, _, code, done := connect("auth tokens create", args, stderr, func(fs *flag.FlagSet) {
		fs.StringVar(&name, "name", "", "what the token is for (required)")
		fs.StringVar(&scopes, "scopes", "read,write,control", "comma-separated: read,write,control,approve,admin")
		fs.StringVar(&expires, "expires", "90d", "lifetime: 12h, 90d or 1y (at most 1 year)")
	})
	if done {
		return code
	}
	if strings.TrimSpace(name) == "" {
		return fail(stderr, errors.New("--name is required"))
	}
	ttl, err := parseExpiry(expires)
	if err != nil {
		return fail(stderr, err)
	}
	var res struct {
		Grant grantRow `json:"grant"`
		Token string   `json:"token"`
	}
	body := map[string]any{"name": name, "scopes": strings.Split(scopes, ","), "ttl_seconds": int64(ttl / time.Second)}
	if err := c.do("POST", "/api/auth/grants", body, &res); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Created personal access token %q (%s), expires %s.\n", res.Grant.Name, res.Grant.ID, day(res.Grant.ExpiresAt, "never"))
	fmt.Fprintf(stdout, "Permissions: %s\n", strings.Join(res.Grant.Scopes, ","))
	fmt.Fprintln(stdout, "This is the only time the token is shown. Copy it now:")
	fmt.Fprintln(stdout, res.Token)
	return 0
}

func tokensList(args []string, stdout, stderr io.Writer) int {
	c, _, code, done := connect("auth tokens list", args, stderr, nil)
	if done {
		return code
	}
	var res struct {
		Grants []grantRow `json:"grants"`
	}
	if err := c.do("GET", "/api/auth/grants", nil, &res); err != nil {
		return fail(stderr, err)
	}
	if len(res.Grants) == 0 {
		fmt.Fprintln(stdout, "No connected assistants or tokens.")
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tKIND\tPERMISSIONS\tLAST USED\tEXPIRES\tHOST")
	for _, g := range res.Grants {
		name := g.Name
		if g.ClientName != "" {
			name = g.ClientName
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", g.ID, name, g.Kind, strings.Join(g.Scopes, ","),
			day(g.LastUsedAt, "never"), day(g.ExpiresAt, "-"), g.LastRedirectHost)
	}
	tw.Flush()
	return 0
}

func tokensRevoke(args []string, stdout, stderr io.Writer) int {
	c, rest, code, done := connect("auth tokens revoke", args, stderr, nil)
	if done {
		return code
	}
	if len(rest) != 1 {
		fmt.Fprint(stderr, "usage: swarm auth tokens revoke <id>\n")
		return 2
	}
	if err := c.do("DELETE", "/api/auth/grants/"+url.PathEscape(rest[0]), nil, nil); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Revoked %s.\n", rest[0])
	return 0
}
