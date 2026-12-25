// Package kit holds small types shared by all domain packages: errors the API
// layer maps to GraphQL codes, Opt for patch inputs, the transaction runner
// and the viewer a read is done for.
package kit

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/internal/store/q"
)

// Shared sentinel errors.
var (
	ErrForbidden = errors.New("forbidden")
	ErrNotFound  = errors.New("not found")
)

// ErrStartOver ends a transaction that must run again from the start: rows it
// locked changed while it waited for them (an issue moved to another project,
// a label to another group), and locking the new rows while it still holds
// the old ones could deadlock with a writer that locks them in order. InTx
// runs it again, up to eight times in all.
var ErrStartOver = errors.New("changed concurrently, try again")

// attempts bounds how often InTx runs a transaction that ends with ErrStartOver.
const attempts = 8

// InTx runs fn in a transaction on pool with base bound to it. A run that
// ends with ErrStartOver is rolled back, releasing its locks, and runs again,
// up to eight times in all.
func InTx(ctx context.Context, pool *pgxpool.Pool, base *q.Queries, fn func(*q.Queries) error) error {
	return InTxWith(ctx, pool, base, func(_ pgx.Tx, tx *q.Queries) error { return fn(tx) })
}

// InTxWith is InTx for callers that need the pgx.Tx as well, for example to
// queue a River job in the same transaction.
func InTxWith(ctx context.Context, pool *pgxpool.Pool, base *q.Queries, fn func(pgx.Tx, *q.Queries) error) error {
	var err error
	for range attempts {
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return fn(tx, base.WithTx(tx)) })
		if !errors.Is(err, ErrStartOver) {
			return err
		}
	}
	slog.Default().Warn("transaction ran out of retries", "attempts", attempts, "error", err)
	return err
}

// Reason is a machine-readable cause of an InputError; the UI translates it.
type Reason string

// Input error reasons.
const (
	ReasonRequired      Reason = "required"
	ReasonTooShort      Reason = "too_short"
	ReasonTooLong       Reason = "too_long"
	ReasonInvalidFormat Reason = "invalid_format"
	ReasonOutOfRange    Reason = "out_of_range"
	ReasonTaken         Reason = "taken"
	ReasonNotFound      Reason = "not_found"
	ReasonWrongProject  Reason = "wrong_project"
	ReasonCycle         Reason = "cycle"
	ReasonArchived      Reason = "archived"
	ReasonNotAllowed    Reason = "not_allowed"
	ReasonMismatch      Reason = "mismatch"
	ReasonTooMany       Reason = "too_many"
	ReasonTooLarge      Reason = "too_large"
	// ReasonNotMember: the user cannot see the private project (not a member
	// and not an Admin).
	ReasonNotMember Reason = "not_member"
)

// InputError reports an invalid input field. Msg is an English fallback;
// clients translate by Reason and Params.
type InputError struct {
	Field  string
	Reason Reason
	Msg    string
	Params map[string]any
}

func (e *InputError) Error() string { return e.Field + ": " + e.Msg }

// Input builds an InputError.
func Input(field string, reason Reason, msg string) *InputError {
	return &InputError{Field: field, Reason: reason, Msg: msg}
}

// With adds a param (e.g. "max": 255) and returns e.
func (e *InputError) With(key string, v any) *InputError {
	if e.Params == nil {
		e.Params = map[string]any{}
	}
	e.Params[key] = v
	return e
}

// NotFoundError reports a missing entity, e.g. NotFoundError{"Issue"}.
type NotFoundError struct{ Entity string }

func (e NotFoundError) Error() string { return e.Entity + " not found" }

// Is makes errors.Is(err, ErrNotFound) true.
func (e NotFoundError) Is(target error) bool { return target == ErrNotFound }

// Opt is a patch field: Set=false keeps the value, Set with nil Value clears it.
type Opt[T any] struct {
	Set   bool
	Value *T
}

// Distinct returns the values of s without repeats, in the order of their
// first occurrence.
func Distinct[T comparable](s []T) []T {
	seen := make(map[T]struct{}, len(s))
	out := make([]T, 0, len(s))
	for _, v := range s {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

// Viewer is who a read is done for. The zero value is a user with no
// memberships and no admin rights: it sees workspace projects only. Domain
// code uses it as access.Viewer, next to the rule; it is declared here so
// that packages access itself builds on, such as audit, can read it too.
type Viewer struct {
	User uuid.UUID
	// All is true for the Owner, Admins and System: they see every project.
	All bool
}

type viewerKey struct{}

// WithViewer returns ctx carrying v.
func WithViewer(ctx context.Context, v Viewer) context.Context {
	return context.WithValue(ctx, viewerKey{}, v)
}

// ViewerFrom returns the viewer in ctx, or the zero Viewer when there is none.
func ViewerFrom(ctx context.Context) Viewer {
	v, _ := ctx.Value(viewerKey{}).(Viewer)
	return v
}
