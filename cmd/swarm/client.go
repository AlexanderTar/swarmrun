package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type client struct {
	base, token string
	http        *http.Client
}

func newClient(home, base string) (*client, error) {
	path := filepath.Join(home, "run", "daemon.token")
	b, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return nil, fmt.Errorf("Can't read the daemon token (%s). Run swarm install.", path)
	}
	return &client{base: strings.TrimRight(base, "/"), token: strings.TrimSpace(string(b)),
		http: &http.Client{Timeout: 5 * time.Minute}}, nil
}

// apiError is a request that got no usable answer: msg is what the user reads,
// and status (a non-2xx answer) or cause (no complete answer) tells a caller why.
type apiError struct {
	msg    string
	status int
	cause  error
}

func (e *apiError) Error() string { return e.msg }
func (e *apiError) Unwrap() error { return e.cause }

func isTimeout(err error) bool {
	ne, ok := errors.AsType[net.Error](err)
	return ok && ne.Timeout()
}

// do sends a request; a non-2xx answer becomes an error with the API's message.
func (c *client) do(method, path string, body, out any) error {
	return c.doCtx(context.Background(), method, path, body, out)
}

func (c *client) doCtx(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if method != http.MethodGet {
		req.Header.Set("X-Swarm-Via", "cli") // contracts W7
	}
	// Inside an agent the session says whose call this is; the daemon uses it only to name the agent
	// in the activity, never to widen what the call may do.
	if ses := os.Getenv("SWARM_SESSION"); ses != "" {
		req.Header.Set("X-Swarm-Session", ses)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		msg := fmt.Sprintf("The daemon isn't running at %s. Run swarm install.", c.base)
		if isTimeout(err) {
			msg = fmt.Sprintf("The daemon at %s didn't answer in time.", c.base)
		}
		return &apiError{msg: msg, cause: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			return &apiError{msg: e.Error.Message, status: resp.StatusCode}
		}
		return &apiError{msg: fmt.Sprintf("daemon returned %d", resp.StatusCode), status: resp.StatusCode}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}
