package api

import (
	"context"
	"net/http"
)

// TailscaleIntegration is GET /v1/integrations/tailscale. The client secret is
// write-only: no response carries it.
type TailscaleIntegration struct {
	Connected bool   `json:"connected"`
	ClientID  string `json:"clientId,omitempty"`
	Tag       string `json:"tag,omitempty"`
	Tailnet   string `json:"tailnet,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
	// DeviceCleanup is whether ended sandboxes' devices are removed at once
	// (the client has the Devices Core scope); nil while not yet known.
	DeviceCleanup *bool `json:"deviceCleanup"`
	// SSH is whether new sandboxes run Tailscale SSH.
	SSH bool `json:"ssh"`
}

// GetTailscaleIntegration reads the team's Tailscale connection.
func (c *Client) GetTailscaleIntegration(ctx context.Context) (*TailscaleIntegration, error) {
	var out TailscaleIntegration
	if _, err := c.do(ctx, http.MethodGet, "/v1/integrations/tailscale", nil, nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutTailscaleIntegration connects (or replaces) the team's Tailscale OAuth
// client. The gateway verifies it with Tailscale first and answers 422 with
// Tailscale's reason when it is refused.
func (c *Client) PutTailscaleIntegration(ctx context.Context, clientID, clientSecret, tag, tailnet string) (*TailscaleIntegration, error) {
	body := struct {
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
		Tag          string `json:"tag,omitempty"`
		Tailnet      string `json:"tailnet,omitempty"`
	}{clientID, clientSecret, tag, tailnet}
	var out TailscaleIntegration
	if _, err := c.do(ctx, http.MethodPut, "/v1/integrations/tailscale", nil, body, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetTailscaleSSH turns Tailscale SSH on or off for sandboxes created from
// now on (PATCH; 409 when Tailscale is not connected).
func (c *Client) SetTailscaleSSH(ctx context.Context, on bool) (*TailscaleIntegration, error) {
	body := struct {
		SSH bool `json:"ssh"`
	}{on}
	var out TailscaleIntegration
	if _, err := c.do(ctx, http.MethodPatch, "/v1/integrations/tailscale", nil, body, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteTailscaleIntegration disconnects Tailscale (204, also when none was
// connected).
func (c *Client) DeleteTailscaleIntegration(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodDelete, "/v1/integrations/tailscale", nil, nil, nil, http.StatusNoContent)
	return err
}
