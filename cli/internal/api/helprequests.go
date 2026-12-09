package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Help requests: an agent in a sandbox asks for a person (the gateway's help request routes; docs-site
// help-requests). They are on for every team, but a deployment can turn them off for one, and then the
// gateway answers every route exactly as it does a route it does not have: 404 "route not found".

// HelpNotOnMessage replaces that 404's message, which on its own reads like a wrong URL or a CLI bug.
const HelpNotOnMessage = "help requests are not turned on for this team: ask the platform operator to enable them"

// helpErr turns the gateway's "route not found" 404 into HelpNotOnMessage. Any other error, including a 404
// for a sandbox or request that does not exist, is returned as it is.
func helpErr(err error) error {
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusNotFound && strings.HasPrefix(e.Message, "route not found") {
		out := *e
		out.Message = HelpNotOnMessage
		return &out
	}
	return err
}

// Help request statuses.
const (
	HelpOpen     = "open"
	HelpDone     = "done"
	HelpTimedOut = "timed_out"
)

// HelpRequest is one help request.
type HelpRequest struct {
	ID          string     `json:"id"`
	SandboxID   string     `json:"sandboxId"`
	SandboxName string     `json:"sandboxName"`
	Reason      string     `json:"reason"`
	Message     string     `json:"message"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"createdAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	ResolvedAt  *time.Time `json:"resolvedAt"`
	ResolvedBy  string     `json:"resolvedBy"`
	LiveViewURL string     `json:"liveViewUrl"`
}

// helpBody is the create body.
type helpBody struct {
	Reason         string `json:"reason"`
	Message        string `json:"message,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

func helpPath(sandbox string, rest ...string) string {
	return "/v1/sandboxes/" + url.PathEscape(sandbox) + "/help-requests" + strings.Join(rest, "")
}

// RaiseHelp asks for a person on a sandbox the caller may use (POST /v1/sandboxes/{id}/help-requests).
func (c *Client) RaiseHelp(ctx context.Context, sandbox, reason, message string, timeoutSeconds int) (*HelpRequest, error) {
	var out HelpRequest
	if _, err := c.do(ctx, http.MethodPost, helpPath(sandbox), nil, helpBody{reason, message, timeoutSeconds}, &out, http.StatusCreated); err != nil {
		return nil, helpErr(err)
	}
	return &out, nil
}

// GetHelp reads a request. waitSeconds above 0 long-polls: the answer comes as soon as the request is no
// longer open, or after that many seconds (the gateway caps it at 50).
func (c *Client) GetHelp(ctx context.Context, sandbox, id string, waitSeconds int) (*HelpRequest, error) {
	q := url.Values{}
	if waitSeconds > 0 {
		q.Set("wait", strconv.Itoa(waitSeconds))
		ctx = lifecycleCall(ctx) // a long-poll outlasts the unary timeout
	}
	var out HelpRequest
	if _, err := c.do(ctx, http.MethodGet, helpPath(sandbox, "/", url.PathEscape(id)), q, nil, &out, http.StatusOK); err != nil {
		return nil, helpErr(err)
	}
	return &out, nil
}

// ListHelp lists a sandbox's requests, newest first; openOnly keeps the ones still waiting.
func (c *Client) ListHelp(ctx context.Context, sandbox string, openOnly bool) ([]HelpRequest, error) {
	q := url.Values{}
	if openOnly {
		q.Set("status", HelpOpen)
	}
	var out struct {
		Requests []HelpRequest `json:"requests"`
	}
	if _, err := c.do(ctx, http.MethodGet, helpPath(sandbox), q, nil, &out, http.StatusOK); err != nil {
		return nil, helpErr(err)
	}
	return out.Requests, nil
}

// ResolveHelp marks a request done, which releases the agent waiting on it.
func (c *Client) ResolveHelp(ctx context.Context, sandbox, id string) (*HelpRequest, error) {
	var out HelpRequest
	if _, err := c.doReplayable(ctx, http.MethodPost, helpPath(sandbox, "/", url.PathEscape(id), "/done"), nil, struct{}{}, &out, http.StatusOK); err != nil {
		return nil, helpErr(err)
	}
	return &out, nil
}

// SandboxHelp is the client a sandbox uses for itself. It holds no API credential: the token is the one the
// platform put in the guest at create (ANONA_HELP_TOKEN), good for these two routes and one sandbox only.
type SandboxHelp struct {
	BaseURL   string
	Token     string
	SandboxID string
	HTTP      *http.Client
}

func (s *SandboxHelp) do(ctx context.Context, method, path string, body any, out any, want int) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.BaseURL, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Anona-Help-Token", s.Token)
	if s.SandboxID != "" {
		req.Header.Set("X-Anona-Sandbox", s.SandboxID)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := s.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 70 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != want {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(data))
		}
		return helpErr(&Error{Status: resp.StatusCode, Message: e.Message, RequestID: resp.Header.Get("X-Request-Id")})
	}
	return json.Unmarshal(data, out)
}

// Raise asks for a person on this sandbox.
func (s *SandboxHelp) Raise(ctx context.Context, reason, message string, timeoutSeconds int) (*HelpRequest, error) {
	var out HelpRequest
	if err := s.do(ctx, http.MethodPost, "/v1/sandbox-help/requests", helpBody{reason, message, timeoutSeconds}, &out, http.StatusCreated); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get reads a request, long-polling for waitSeconds while it is open.
func (s *SandboxHelp) Get(ctx context.Context, id string, waitSeconds int) (*HelpRequest, error) {
	var out HelpRequest
	path := "/v1/sandbox-help/requests/" + url.PathEscape(id)
	if waitSeconds > 0 {
		path += "?wait=" + fmt.Sprint(waitSeconds)
	}
	if err := s.do(ctx, http.MethodGet, path, nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
