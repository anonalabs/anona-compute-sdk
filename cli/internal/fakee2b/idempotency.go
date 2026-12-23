package fakee2b

import (
	"bytes"
	"encoding/json"
	"net/http"
)

// idemRecord is what the fake keeps for one Idempotency-Key: the request it
// was first used with and, once it succeeded, the answer.
type idemRecord struct {
	request string
	status  int
	body    []byte
}

// idempotent honours Idempotency-Key on a create or fork the way the gateway
// does, enough for the CLI's retries to be checked end to end: a key seen
// with a 201 replays that answer (Idempotent-Replayed: true) without making
// another sandbox, a key seen with a different method, path or JSON body is a
// 409 idempotency_request_mismatch, and a key whose request did not succeed
// runs it again. A fault with AfterHandling still records the 201 it hides,
// as the gateway records a create whose answer a proxy then lost.
// IgnoreIdempotency turns it off, as a gateway that predates the header.
func (s *Server) idempotent(h func(http.ResponseWriter, *http.Request, []byte)) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, r *http.Request, body []byte) {
		key := r.Header.Get("Idempotency-Key")
		s.mu.Lock()
		ignore := s.IgnoreIdempotency
		s.mu.Unlock()
		if key == "" || ignore {
			h(w, r, body)
			return
		}
		request := r.Method + " " + r.URL.Path + " " + normalJSON(body)
		s.mu.Lock()
		rec := s.idem[key]
		s.mu.Unlock()
		if rec != nil {
			if rec.request != request {
				w.Header().Set("Should-Retry", "false")
				writeErrCode(w, http.StatusConflict, "idempotency_request_mismatch",
					"this Idempotency-Key was already used with a different request; use a new key for a different sandbox")
				return
			}
			s.mu.Lock()
			s.replays++
			s.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Idempotent-Replayed", "true")
			w.WriteHeader(rec.status)
			_, _ = w.Write(rec.body)
			return
		}
		rw := &recorder{h: http.Header{}}
		h(rw, r, body)
		if rw.status == http.StatusCreated {
			s.mu.Lock()
			if s.idem == nil {
				s.idem = map[string]*idemRecord{}
			}
			s.idem[key] = &idemRecord{request: request, status: rw.status, body: rw.buf.Bytes()}
			s.mu.Unlock()
		}
		for k, v := range rw.h {
			w.Header()[k] = v
		}
		w.WriteHeader(rw.status)
		_, _ = w.Write(rw.buf.Bytes())
	}
}

// IdempotentReplays is how many requests were answered from a recorded key.
func (s *Server) IdempotentReplays() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replays
}

// SandboxCount is how many sandboxes the fake has made, deleted ones included.
func (s *Server) SandboxCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.order)
}

// normalJSON is body re-encoded with sorted keys, so two bodies that differ
// only in key order or spacing compare equal; a body that is not JSON is kept
// as it is.
func normalJSON(body []byte) string {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return string(body)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// recorder captures a handler's answer so idempotent can keep it.
type recorder struct {
	h      http.Header
	status int
	buf    bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.h }
func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.buf.Write(b)
}
func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
