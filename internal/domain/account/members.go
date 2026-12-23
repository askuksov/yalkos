package account

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/store/q"
)

// ListMembers returns every user of the workspace (visible to all members).
func (s *Service) ListMembers(ctx context.Context, _ User) ([]User, error) {
	rows, err := s.q.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	out := make([]User, 0, len(rows))
	for _, r := range rows {
		out = append(out, toUser(r))
	}
	return out, nil
}

func (s *Service) target(ctx context.Context, id uuid.UUID) (q.User, error) {
	u, err := s.q.GetUserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return q.User{}, kit.Input("userId", kit.ReasonNotFound, "no such user")
	}
	if err != nil {
		return q.User{}, fmt.Errorf("find user: %w", err)
	}
	return u, nil
}

// UpdateMemberRole switches a user between admin and member. Owner only, not on self.
func (s *Service) UpdateMemberRole(ctx context.Context, actor User, userID uuid.UUID, role Role) error {
	if actor.Role != RoleOwner || userID == actor.ID {
		return ErrForbidden
	}
	if role != RoleAdmin && role != RoleMember {
		return kit.Input("role", kit.ReasonInvalidFormat, "must be admin or member")
	}
	t, err := s.target(ctx, userID)
	if err != nil {
		return err
	}
	if Role(t.Role) == RoleOwner {
		return ErrForbidden
	}
	return s.inTx(ctx, func(tx *q.Queries) error {
		if _, err := tx.UpdateUserRole(ctx, q.UpdateUserRoleParams{ID: userID, Role: string(role)}); err != nil {
			return err
		}
		if role == RoleMember {
			// A member cannot invite: their pending invites and the emails
			// still waiting for them go away.
			return revokeInvitesOf(ctx, tx, userID)
		}
		return nil
	})
}

// SetMemberDisabled disables or re-enables a user (Owner and Admin; never the
// Owner, never oneself). Disabling ends the user's sessions, revokes their
// pending invites, deletes their password reset links and cancels their
// waiting notification emails; their API keys stop working because key lookup skips disabled users.
func (s *Service) SetMemberDisabled(ctx context.Context, actor User, userID uuid.UUID, disabled bool) error {
	if !actor.IsAdmin() || userID == actor.ID {
		return ErrForbidden
	}
	t, err := s.target(ctx, userID)
	if err != nil {
		return err
	}
	if Role(t.Role) == RoleOwner {
		return ErrForbidden
	}
	return s.inTx(ctx, func(tx *q.Queries) error {
		if _, err := tx.SetUserDisabled(ctx, q.SetUserDisabledParams{ID: userID, Disabled: disabled}); err != nil {
			return err
		}
		if disabled {
			if err := revokeInvitesOf(ctx, tx, userID); err != nil {
				return err
			}
			// Reset links go too, with their waiting emails, so enabling
			// the user again does not bring an old link back.
			if err := tx.DeleteUserPasswordResets(ctx, userID); err != nil {
				return err
			}
			// Notification emails still waiting are not sent to them.
			if err := tx.CancelNotificationEmailsTo(ctx, userID); err != nil {
				return err
			}
			return tx.DeleteUserSessions(ctx, userID)
		}
		return nil
	})
}

// Member returns one user by ID.
func (s *Service) Member(ctx context.Context, id uuid.UUID) (User, error) {
	u, err := s.target(ctx, id)
	if err != nil {
		return User{}, err
	}
	return toUser(u), nil
}

// UsersByIDs loads users (disabled included) in the order of ids; missing ones are omitted.
func (s *Service) UsersByIDs(ctx context.Context, ids []uuid.UUID) ([]User, error) {
	rows, err := s.q.ListUsersByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("users by ids: %w", err)
	}
	byID := make(map[uuid.UUID]q.User, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	out := make([]User, 0, len(ids))
	for _, id := range ids {
		if u, ok := byID[id]; ok {
			out = append(out, toUser(u))
		}
	}
	return out, nil
}

// revokeInvitesOf revokes the pending invites a user created and cancels
// their waiting emails.
func revokeInvitesOf(ctx context.Context, tx *q.Queries, userID uuid.UUID) error {
	if err := tx.CancelInviteEmailsByCreator(ctx, userID); err != nil {
		return err
	}
	return tx.RevokeInvitesByCreator(ctx, userID)
}
