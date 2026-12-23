package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// idempotencyKeyFlag registers --idempotency-key on c, a command that starts
// sandboxes; what is what a rerun with the key gets back.
func idempotencyKeyFlag(c *cobra.Command, key *string, what string) {
	c.Flags().StringVar(key, "idempotency-key", "",
		"send this idempotency key (1-255 of a-z, 0-9 and -) instead of a new one; after an outcome the command reported as unknown, "+
			"rerun with the key it printed to get "+what)
}

// checkIdempotencyKey validates an --idempotency-key value; "" means pick one.
func checkIdempotencyKey(key string) error {
	if key == "" || api.ValidIdempotencyKey(key) {
		return nil
	}
	return usageErr("--idempotency-key %q: use 1 to 255 lowercase letters (a-z), digits or hyphens, such as a lowercase UUID", key)
}

// keyOr is key, or a new random key when it is "".
func keyOr(key string) string {
	if key != "" {
		return key
	}
	return api.NewIdempotencyKey()
}

// keyedError is a create or fork failure with the idempotency key it was sent
// with, so --json can print it and a person can rerun with it.
type keyedError struct {
	err error
	key string
	// op is the command, as the rerun hint names it: create, run or fork.
	op string
	// unknown marks an outcome the CLI itself could not settle (it gave up
	// waiting), on top of what api.Error.OutcomeUnknown reports.
	unknown bool
	// batch marks one create of a --count batch, which is rerun on its own.
	batch bool
}

func (e *keyedError) Error() string { return e.err.Error() }
func (e *keyedError) Unwrap() error { return e.err }

// withKey attaches key to a failed create or fork. given says the key came
// from --idempotency-key rather than the CLI.
//
// A key-mismatch refusal means the server saw the key with two different
// requests. With a key the CLI picked, that is a bug: it sends one body per
// key on every retry. With a given key it is the options having changed since
// the run that printed it.
func withKey(err error, key, op string, given, unknown bool) error {
	if err == nil {
		return nil
	}
	if api.CodeOf(err) == api.CodeIdempotencyMismatch {
		if given {
			err = fmt.Errorf("idempotency key %s was already used with different options: rerun with exactly the options of the %s that printed it, or leave out --idempotency-key to start a new sandbox: %w", key, op, err)
		} else {
			err = fmt.Errorf("this is a bug in %s: idempotency key %s reached the server with two different requests, "+
				"which the CLI never sends; please report it: %w", BinaryName, key, err)
		}
	}
	return &keyedError{err: err, key: key, op: op, unknown: unknown}
}

// outcomeUnknown reports a failure after which a sandbox may still exist.
func outcomeUnknown(err error) bool {
	var ke *keyedError
	if errors.As(err, &ke) && ke.unknown {
		return true
	}
	var apiErr *api.Error
	return errors.As(err, &apiErr) && apiErr.OutcomeUnknown
}

// idempotencyKeyOfErr is the key a failed create or fork was sent with, or "".
func idempotencyKeyOfErr(err error) string {
	var ke *keyedError
	if errors.As(err, &ke) {
		return ke.key
	}
	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		return apiErr.IdempotencyKey
	}
	return ""
}

// rerunHint is the line printed on stderr, in human output, after a create or
// fork whose outcome is unknown: how to get the same sandbox rather than a
// new one. It is "" for any other failure, and for a key the server will not
// settle any more (rerunning with it gets the same refusal).
func rerunHint(err error) string {
	if !outcomeUnknown(err) || api.CodeOf(err) == api.CodeIdempotencyOutcomeUnknown {
		return ""
	}
	var ke *keyedError
	if !errors.As(err, &ke) || ke.key == "" {
		return ""
	}
	switch {
	case ke.batch:
		return fmt.Sprintf("to get that sandbox instead of a new one, run `%s create` with the same options, without --count, and with --idempotency-key %s", BinaryName, ke.key)
	case ke.op == "fork":
		return fmt.Sprintf("to get the same forks instead of new ones, rerun the same `%s fork` with --idempotency-key %s", BinaryName, ke.key)
	default:
		return fmt.Sprintf("to get the same sandbox instead of a new one, rerun the same `%s %s` with --idempotency-key %s", BinaryName, ke.op, ke.key)
	}
}
