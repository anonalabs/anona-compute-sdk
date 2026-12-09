package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Snapshot is a named snapshot (POST /sandboxes/{id}/snapshots, GET
// /snapshots): E2B's SnapshotInfo (snapshotID, names) with the gateway's own
// fields after it.
type Snapshot struct {
	SnapshotID      string    `json:"snapshotID"`
	Names           []string  `json:"names"`
	SourceSandboxID string    `json:"sourceSandboxID,omitempty"`
	TemplateID      string    `json:"templateID,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	Status          string    `json:"status,omitempty"`
	Size            string    `json:"size,omitempty"`
	CPUCount        int       `json:"cpuCount,omitempty"`
	MemoryMB        int       `json:"memoryMB,omitempty"`
	DiskSizeMB      int       `json:"diskSizeMB,omitempty"`
	SizeBytes       *int64    `json:"sizeBytes"`
}

// CreateSnapshot calls POST /sandboxes/{sandboxID}/snapshots. A snapshot is
// a checkpoint, not a create, so it is not retried once sent: a second one
// would be a second snapshot.
func (c *Client) CreateSnapshot(ctx context.Context, sandboxID, name string) (*Snapshot, error) {
	ctx = lifecycleCall(ctx)
	body := map[string]string{}
	if name != "" {
		body["name"] = name
	}
	var out Snapshot
	if _, err := c.do(ctx, http.MethodPost, sandboxPath(sandboxID, "/snapshots"), nil, body, &out, http.StatusCreated); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListSnapshots calls GET /snapshots, following x-next-token through every
// page. sandboxID narrows it to the snapshots of one sandbox.
func (c *Client) ListSnapshots(ctx context.Context, sandboxID string) ([]Snapshot, error) {
	var all []Snapshot
	token := ""
	for page := 0; page < 1000; page++ {
		q := url.Values{"limit": {strconv.Itoa(100)}}
		if sandboxID != "" {
			q.Set("sandboxID", sandboxID)
		}
		if token != "" {
			q.Set("nextToken", token)
		}
		var out []Snapshot
		res, err := c.do(ctx, http.MethodGet, "/snapshots", q, nil, &out, http.StatusOK)
		if err != nil {
			return nil, err
		}
		all = append(all, out...)
		if token = res.Header.Get("X-Next-Token"); token == "" {
			break
		}
	}
	return all, nil
}

// GetSnapshot calls GET /v1/snapshots/{ref} (an id or a name).
func (c *Client) GetSnapshot(ctx context.Context, ref string) (*Snapshot, error) {
	var out Snapshot
	if _, err := c.do(ctx, http.MethodGet, "/v1/snapshots/"+url.PathEscape(ref), nil, nil, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSnapshot calls DELETE /v1/snapshots/{ref} (an id or a name).
func (c *Client) DeleteSnapshot(ctx context.Context, ref string) error {
	_, err := c.do(ctx, http.MethodDelete, "/v1/snapshots/"+url.PathEscape(ref), nil, nil, nil, http.StatusNoContent)
	return err
}

// RollbackResult is POST /sandboxes/{id}/rollback's answer.
type RollbackResult struct {
	SandboxID  string `json:"sandboxID"`
	SnapshotID string `json:"snapshotID"`
	Status     string `json:"status"`
}

// Rollback calls POST /sandboxes/{sandboxID}/rollback: the sandbox, keeping
// its ID, goes back to snapshot (an ID or name) taken of it. Not retried once
// sent, like a snapshot: it replaces what the sandbox holds.
func (c *Client) Rollback(ctx context.Context, sandboxID, snapshot string) (*RollbackResult, error) {
	ctx = lifecycleCall(ctx)
	var out RollbackResult
	if _, err := c.do(ctx, http.MethodPost, sandboxPath(sandboxID, "/rollback"), nil,
		map[string]string{"snapshotID": snapshot}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
