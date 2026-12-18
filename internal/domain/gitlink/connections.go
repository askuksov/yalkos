package gitlink

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/live"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Provider is the kind of git hosting a connection receives events from.
type Provider string

// Providers; each needs its parser package imported (see githost.Lookup).
const (
	ProviderForgejo   Provider = "forgejo"
	ProviderGitHub    Provider = "github"
	ProviderGitLab    Provider = "gitlab"
	ProviderBitbucket Provider = "bitbucket"
)

// Connection is a registered hosting. Its secret is never part of it: it is
// shown once, when created or regenerated.
type Connection struct {
	ID                   uuid.UUID
	Provider             Provider
	Name                 string
	Enabled              bool
	CreatedAt, UpdatedAt time.Time
	LastEventAt          *time.Time
	Repositories         int
}

// CreateInput is a new connection.
type CreateInput struct {
	Name     string
	Provider Provider
}

// Patch changes a connection; nil fields keep their value.
type Patch struct {
	Name    *string
	Enabled *bool
}

func connectionOut(r q.GetGitConnectionRow) Connection {
	return Connection{
		ID: r.ID, Provider: Provider(r.Provider), Name: r.Name, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, LastEventAt: r.LastEventAt, Repositories: int(r.Repositories),
	}
}

// WebhookURL is the address a hosting sends the connection's events to.
func (s *Service) WebhookURL(id uuid.UUID) string {
	return s.opts.BaseURL + "/api/git/" + id.String()
}

// List returns all connections, newest first.
func (s *Service) List(ctx context.Context, actor account.User) ([]Connection, error) {
	if err := authorize(actor); err != nil {
		return nil, err
	}
	rows, err := s.q.ListGitConnections(ctx)
	if err != nil {
		return nil, fmt.Errorf("list git connections: %w", err)
	}
	out := make([]Connection, len(rows))
	for i, r := range rows {
		out[i] = connectionOut(q.GetGitConnectionRow(r))
	}
	return out, nil
}

// Get returns one connection.
func (s *Service) Get(ctx context.Context, actor account.User, id uuid.UUID) (Connection, error) {
	if err := authorize(actor); err != nil {
		return Connection{}, err
	}
	return s.get(ctx, s.q, id)
}

func (s *Service) get(ctx context.Context, db *q.Queries, id uuid.UUID) (Connection, error) {
	r, err := db.GetGitConnection(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connection{}, errNotFound
	}
	if err != nil {
		return Connection{}, fmt.Errorf("get git connection: %w", err)
	}
	return connectionOut(r), nil
}

// Create registers a connection and returns it with its generated secret.
func (s *Service) Create(ctx context.Context, actor account.User, in CreateInput) (Connection, string, error) {
	if err := authorize(actor); err != nil {
		return Connection{}, "", err
	}
	name, err := validName(in.Name)
	if err != nil {
		return Connection{}, "", err
	}
	if err := validProvider(in.Provider); err != nil {
		return Connection{}, "", err
	}
	secret := auth.NewWebhookSecret()
	var out Connection
	err = s.inTx(ctx, func(tx *q.Queries) error {
		// Lock first: the count and the insert must not interleave with another creation.
		if err := tx.LockWorkspaceForGit(ctx); err != nil {
			return fmt.Errorf("lock workspace: %w", err)
		}
		n, err := tx.CountGitConnections(ctx)
		if err != nil {
			return fmt.Errorf("count git connections: %w", err)
		}
		if n >= maxConnections {
			return kit.Input("name", kit.ReasonTooMany, "a workspace can have at most 50 git connections").With("max", maxConnections)
		}
		id, err := tx.CreateGitConnection(ctx, q.CreateGitConnectionParams{
			Provider: string(in.Provider), Name: name, Secret: secret, CreatedBy: &actor.ID, Now: s.opts.Now(),
		})
		if err != nil {
			return fmt.Errorf("create git connection: %w", err)
		}
		out, err = s.get(ctx, tx, id)
		return err
	})
	if err != nil {
		return Connection{}, "", err
	}
	return out, secret, nil
}

// change locks a connection, lets mutate edit it and stores the result.
func (s *Service) change(ctx context.Context, actor account.User, id uuid.UUID, mutate func(p *q.UpdateGitConnectionParams) error) (Connection, error) {
	if err := authorize(actor); err != nil {
		return Connection{}, err
	}
	var out Connection
	err := s.inTx(ctx, func(tx *q.Queries) error {
		cur, err := tx.GetGitConnectionForNoKeyUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return fmt.Errorf("lock git connection: %w", err)
		}
		p := q.UpdateGitConnectionParams{ID: id, Name: cur.Name, Enabled: cur.Enabled, Secret: cur.Secret, Now: s.opts.Now()}
		if err := mutate(&p); err != nil {
			return err
		}
		if err := tx.UpdateGitConnection(ctx, p); err != nil {
			return fmt.Errorf("update git connection: %w", err)
		}
		out, err = s.get(ctx, tx, id)
		return err
	})
	return out, err
}

// Update applies a patch.
func (s *Service) Update(ctx context.Context, actor account.User, id uuid.UUID, patch Patch) (Connection, error) {
	return s.change(ctx, actor, id, func(p *q.UpdateGitConnectionParams) error {
		if patch.Name != nil {
			name, err := validName(*patch.Name)
			if err != nil {
				return err
			}
			p.Name = name
		}
		if patch.Enabled != nil {
			p.Enabled = *patch.Enabled
		}
		return nil
	})
}

// RotateSecret replaces the secret and returns the new one.
func (s *Service) RotateSecret(ctx context.Context, actor account.User, id uuid.UUID) (string, error) {
	secret := auth.NewWebhookSecret()
	_, err := s.change(ctx, actor, id, func(p *q.UpdateGitConnectionParams) error {
		p.Secret = secret
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// Delete removes a connection with its repositories, objects, links and events.
// The links of any number of issues and milestones go with it, so open
// browsers are told to reload everything.
func (s *Service) Delete(ctx context.Context, actor account.User, id uuid.UUID) error {
	if err := authorize(actor); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *q.Queries) error {
		if _, err := tx.GetGitConnectionForUpdate(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		} else if err != nil {
			return fmt.Errorf("lock git connection: %w", err)
		}
		if err := tx.DeleteGitConnection(ctx, id); err != nil {
			return fmt.Errorf("delete git connection: %w", err)
		}
		if s.live == nil {
			return nil
		}
		if err := s.live.Publish(ctx, tx, live.Event{Kind: live.KindReset}); err != nil {
			return fmt.Errorf("publish reset: %w", err)
		}
		return nil
	})
}
