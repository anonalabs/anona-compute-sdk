package api

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
)

// IdempotencyHeader names a create or fork so that sending it again returns
// the first request's answer (the same sandbox) instead of starting another.
// The server keeps a key for 24 hours, scoped to the team, and binds it to the
// first request's method, path and body.
const IdempotencyHeader = "Idempotency-Key"

// Error codes the server answers a keyed request with.
const (
	// CodeIdempotencyMismatch: the key was already used with a different
	// request. The CLI never sends one key with two bodies, so for it this
	// is a bug.
	CodeIdempotencyMismatch = "idempotency_request_mismatch"
	// CodeIdempotencyInProgress: the first request with the key has not
	// finished yet (409, Should-Retry: true).
	CodeIdempotencyInProgress = "idempotency_in_progress"
	// CodeIdempotencyOutcomeUnknown: the first request never recorded a
	// result and the server will not run it again (422, Should-Retry: false).
	CodeIdempotencyOutcomeUnknown = "idempotency_outcome_unknown"
)

var idempotencyKeyPattern = regexp.MustCompile(`^[a-z0-9-]{1,255}$`)

// ValidIdempotencyKey reports whether k is a key the server accepts: 1 to 255
// lowercase letters, digits or hyphens, such as a lowercase UUID.
func ValidIdempotencyKey(k string) bool { return idempotencyKeyPattern.MatchString(k) }

// NewIdempotencyKey returns a random lowercase UUID (version 4).
func NewIdempotencyKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails (Go 1.24+)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

type idempotencyKeyCtx struct{}

// WithIdempotencyKey makes the create or fork sent on ctx carry key, on its
// first attempt and on every retry. Without it, CreateSandbox and ForkSandbox
// pick a new key for each call.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempotencyKeyCtx{}, key)
}

func idempotencyKeyOf(ctx context.Context) string {
	k, _ := ctx.Value(idempotencyKeyCtx{}).(string)
	return k
}

// ensureIdempotencyKey is ctx with a key, a new one if ctx has none.
func ensureIdempotencyKey(ctx context.Context) context.Context {
	if idempotencyKeyOf(ctx) != "" {
		return ctx
	}
	return WithIdempotencyKey(ctx, NewIdempotencyKey())
}
