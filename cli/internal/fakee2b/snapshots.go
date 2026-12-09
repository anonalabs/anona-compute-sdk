package fakee2b

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// fakeSnapshot is a named snapshot the fake keeps (POST
// /sandboxes/{id}/snapshots). A create whose templateID is its id or name runs
// its source's template.
type fakeSnapshot struct {
	id, name, source, template string
	created                    time.Time
}

func (s *Server) snapshotJSON(n *fakeSnapshot) map[string]any {
	names := []string{}
	if n.name != "" {
		names = append(names, n.name)
	}
	return map[string]any{"snapshotID": n.id, "names": names, "sourceSandboxID": n.source, "templateID": n.template,
		"createdAt": n.created.UTC().Format(time.RFC3339Nano), "status": "ready", "cpuCount": 2, "memoryMB": 512,
		"diskSizeMB": 1024, "sizeBytes": nil}
}

// snapshotLocked finds a live snapshot by id or name.
func (s *Server) snapshotLocked(ref string) *fakeSnapshot {
	for _, n := range s.snapshots {
		if n.id == ref || (n.name != "" && n.name == ref) {
			return n
		}
	}
	return nil
}

func (s *Server) registerSnapshots(mux *http.ServeMux) {
	mux.HandleFunc("POST /sandboxes/{sandboxID}/snapshots", s.auth(func(w http.ResponseWriter, r *http.Request, body []byte) {
		var req struct {
			Name   string `json:"name"`
			Memory *bool  `json:"memory"`
		}
		if len(body) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				writeErr(w, r, 400, "invalid body")
				return
			}
		}
		if req.Memory != nil && !*req.Memory {
			writeErr(w, r, 400, "memory=false is not supported: filesystem-only snapshots are not available")
			return
		}
		s.mu.Lock()
		src := s.lookup(w, r)
		if src == nil {
			s.mu.Unlock()
			return
		}
		if spotRefusal(w, r, src, "snapshotted", "spot_not_snapshottable") {
			s.mu.Unlock()
			return
		}
		if src.State != "running" {
			s.mu.Unlock()
			writeErr(w, r, 409, "sandbox is not running: only a running sandbox can be snapshotted; resume it first")
			return
		}
		if req.Name != "" {
			for id, n := range s.snapshots {
				if n.name == req.Name {
					delete(s.snapshots, id)
				}
			}
		}
		s.nextSnapshot++
		n := &fakeSnapshot{id: fmt.Sprintf("snap_%024x", s.nextSnapshot), name: req.Name, source: src.ID, template: src.TemplateID,
			created: time.Now().Add(time.Duration(s.nextSnapshot) * time.Millisecond)}
		if s.snapshots == nil {
			s.snapshots = map[string]*fakeSnapshot{}
		}
		s.snapshots[n.id] = n
		out := s.snapshotJSON(n)
		s.mu.Unlock()
		writeJSON(w, http.StatusCreated, out)
	}))
	mux.HandleFunc("GET /snapshots", s.auth(func(w http.ResponseWriter, r *http.Request, _ []byte) {
		source := r.URL.Query().Get("sandboxID")
		s.mu.Lock()
		out := []map[string]any{}
		for _, n := range s.snapshots {
			if source == "" || n.source == source {
				out = append(out, s.snapshotJSON(n))
			}
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, out)
	}))
	mux.HandleFunc("GET /v1/snapshots/{ref}", s.auth(func(w http.ResponseWriter, r *http.Request, _ []byte) {
		s.mu.Lock()
		n := s.snapshotLocked(r.PathValue("ref"))
		var out map[string]any
		if n != nil {
			out = s.snapshotJSON(n)
		}
		s.mu.Unlock()
		if n == nil {
			writeErr(w, r, 404, fmt.Sprintf("snapshot %q not found", r.PathValue("ref")))
			return
		}
		writeJSON(w, http.StatusOK, out)
	}))
	mux.HandleFunc("DELETE /v1/snapshots/{ref}", s.auth(func(w http.ResponseWriter, r *http.Request, _ []byte) {
		s.mu.Lock()
		n := s.snapshotLocked(r.PathValue("ref"))
		if n != nil {
			delete(s.snapshots, n.id)
		}
		s.mu.Unlock()
		if n == nil {
			writeErr(w, r, 404, fmt.Sprintf("snapshot %q not found", r.PathValue("ref")))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	// Rollback in place (gateway handlers/sandboxes/rollback.go): only to a
	// snapshot of the same sandbox, only while it runs.
	mux.HandleFunc("POST /sandboxes/{sandboxID}/rollback", s.auth(func(w http.ResponseWriter, r *http.Request, body []byte) {
		var req struct {
			SnapshotID string `json:"snapshotID"`
		}
		if err := json.Unmarshal(body, &req); err != nil || req.SnapshotID == "" {
			writeErr(w, r, 400, "snapshotID is required")
			return
		}
		s.mu.Lock()
		src := s.lookup(w, r)
		if src == nil {
			s.mu.Unlock()
			return
		}
		if spotRefusal(w, r, src, "rolled back", "spot_not_snapshottable") {
			s.mu.Unlock()
			return
		}
		n := s.snapshotLocked(req.SnapshotID)
		id, state := src.ID, src.State
		s.mu.Unlock()
		switch {
		case n == nil:
			writeErr(w, r, 404, fmt.Sprintf("snapshot %q not found", req.SnapshotID))
		case n.source != id:
			writeErr(w, r, 400, fmt.Sprintf("snapshot %s was taken of sandbox %q, not %q: a sandbox can be rolled back only to its own snapshots", n.id, n.source, id))
		case state != "running":
			writeErrCode(w, 409, "sandbox_not_running", "sandbox is not running: only a running sandbox can be rolled back; resume it first")
		default:
			writeJSON(w, http.StatusOK, map[string]any{"sandboxID": id, "snapshotID": n.id, "status": "success"})
		}
	}))
}

// snapshotTemplate is the template a create from a snapshot ref runs, or ref
// itself when it names no snapshot. Call with mu held.
func (s *Server) snapshotTemplateLocked(ref string) string {
	if n := s.snapshotLocked(ref); n != nil {
		return n.template
	}
	return ref
}
