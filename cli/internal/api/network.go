package api

import (
	"context"
	"encoding/json"
	"net/http"
)

// NetworkRule is one egress rule of an effective policy. Only what the CLI
// shows is decoded; the gateway never returns a secret value here.
type NetworkRule struct {
	Name  string `json:"name"`
	Match struct {
		Host string `json:"host"`
		SNI  string `json:"sni"`
	} `json:"match"`
}

// EffectiveNetwork is GET /v1/sandboxes/{id}/network/effective: the policy a
// sandbox runs with and where it came from.
type EffectiveNetwork struct {
	SandboxID string `json:"sandboxID"`
	Source    string `json:"source"`
	Tier      string `json:"tier"`
	Policy    struct {
		AllowInternetAccess bool          `json:"allowInternetAccess"`
		AllowOut            []string      `json:"allowOut"`
		DenyOut             []string      `json:"denyOut"`
		Rules               []NetworkRule `json:"rules"`
	} `json:"policy"`
	Warnings []string `json:"warnings,omitempty"`
}

// WarningsHeader carries the warnings of a network update, a JSON array of
// strings, because the update's own answer is an empty 204.
const WarningsHeader = "X-Anona-Warnings"

// Network reads the policy a sandbox runs with.
func (c *Client) Network(ctx context.Context, id string) (*EffectiveNetwork, error) {
	var out EffectiveNetwork
	if _, err := c.do(ctx, http.MethodGet, "/v1"+sandboxPath(id, "/network/effective"), nil, nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateNetwork replaces a running sandbox's network policy (PUT
// /sandboxes/{id}/network) with body, a flat policy document. It returns the
// gateway's warnings about what it changed or dropped.
func (c *Client) UpdateNetwork(ctx context.Context, id string, body json.RawMessage) ([]string, error) {
	resp, err := c.do(ctx, http.MethodPut, sandboxPath(id, "/network"), nil, body, nil, http.StatusNoContent)
	if err != nil {
		return nil, err
	}
	var ws []string
	if h := resp.Header.Get(WarningsHeader); h != "" {
		_ = json.Unmarshal([]byte(h), &ws)
	}
	return ws, nil
}
