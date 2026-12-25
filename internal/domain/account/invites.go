package account

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/store/q"
)

// Invite is a pending invitation. URL and EmailQueued are set only in the
// CreateInvite result.
type Invite struct {
	ID        uuid.UUID
	Role      Role
	CreatedAt time.Time
	ExpiresAt time.Time
	URL       string
	// Email is the address the invite is meant for; empty when none was given.
	Email string
	// EmailStatus tells how the invite email went: "" (none sent), "pending",
	// "sent" or "failed"; EmailError is the delivery error of a failed one.
	EmailStatus string
	EmailError  string
	EmailQueued bool
}

func toInvite(i q.Invite) Invite {
	return Invite{ID: i.ID, Role: Role(i.Role), CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt, Email: deref(i.Email)}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// emailStatusOf maps a stored message status to what the invite list shows:
// a message waiting for a retry is still pending, and a canceled one belongs
// to an invite that is no longer listed.
func emailStatusOf(status string) string {
	switch status {
	case "pending", "retrying":
		return "pending"
	case "sent", "failed":
		return status
	default:
		return ""
	}
}

// canInvite: Owner and Admin may invite members; only the Owner may invite admins.
func canInvite(u User, role Role) bool {
	if u.Disabled {
		return false
	}
	switch role {
	case RoleMember:
		return u.IsAdmin()
	case RoleAdmin:
		return u.Role == RoleOwner
	default:
		return false
	}
}

// CreateInvite makes a single-use invite link valid for days (1–30). With an
// address (addr not empty) the invite remembers it and, when email is on, an
// invite email is queued in the same transaction.
func (s *Service) CreateInvite(ctx context.Context, actor User, role Role, days int, addr string) (Invite, error) {
	if role != RoleMember && role != RoleAdmin {
		return Invite{}, kit.Input("role", kit.ReasonInvalidFormat, "must be admin or member")
	}
	if !canInvite(actor, role) {
		return Invite{}, ErrForbidden
	}
	if days < 1 || days > 30 {
		return Invite{}, kit.Input("expiresInDays", kit.ReasonOutOfRange, "must be 1–30").With("min", 1).With("max", 30)
	}
	var to *string
	if addr = strings.TrimSpace(addr); addr != "" {
		v, err := bareAddress(addr)
		if err != nil {
			return Invite{}, err
		}
		_, err = s.q.GetUserByEmail(ctx, v)
		if err == nil {
			return Invite{}, kit.Input("email", kit.ReasonTaken, "this email is already used")
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Invite{}, fmt.Errorf("find user by email: %w", err)
		}
		to = &v
	}
	token, hash := auth.NewToken()
	url := s.baseURL + "/invite/" + token
	expires := s.now().Add(time.Duration(days) * 24 * time.Hour)

	mailer := s.mailerOn()
	var msg mail.Message
	if to != nil && mailer != nil {
		var err error
		msg, err = mail.Render(mail.KindInvite, "en", *to, mail.InviteData{
			InviterName: actor.Name, Role: string(role), URL: url, BaseURL: s.baseURL, ExpiresAt: expires,
		})
		if err != nil {
			return Invite{}, fmt.Errorf("render invite email: %w", err)
		}
	}

	var inv Invite
	err := kit.InTxWith(ctx, s.pool, s.q, func(tx pgx.Tx, db *q.Queries) error {
		row, err := db.CreateInvite(ctx, q.CreateInviteParams{
			TokenHash: hash, Role: string(role), CreatedBy: actor.ID, ExpiresAt: expires, Email: to,
		})
		if err != nil {
			return err
		}
		inv = toInvite(row)
		if to == nil || mailer == nil {
			return nil
		}
		inv.EmailQueued, err = mailer.Queue(ctx, tx, db, email.Outgoing{Kind: mail.KindInvite, Message: msg, InviteID: &row.ID})
		if inv.EmailQueued {
			inv.EmailStatus = "pending"
		}
		return err
	})
	if err != nil {
		return Invite{}, fmt.Errorf("create invite: %w", err)
	}
	inv.URL = url
	return inv, nil
}

// ListInvites returns active invites (Owner and Admin only).
func (s *Service) ListInvites(ctx context.Context, actor User) ([]Invite, error) {
	if !actor.IsAdmin() {
		return nil, ErrForbidden
	}
	rows, err := s.q.ListActiveInvites(ctx, s.now())
	if err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	out := make([]Invite, 0, len(rows))
	for _, r := range rows {
		inv := Invite{
			ID: r.ID, Role: Role(r.Role), CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, Email: deref(r.Email),
			EmailStatus: emailStatusOf(r.EmailStatus),
		}
		// The error of an attempt that will be retried is not final: only a
		// failed email shows it.
		if inv.EmailStatus == "failed" {
			inv.EmailError = r.EmailError
		}
		out = append(out, inv)
	}
	return out, nil
}

// RevokeInvite cancels an unused invite and its waiting email (Owner and
// Admin only).
func (s *Service) RevokeInvite(ctx context.Context, actor User, id uuid.UUID) error {
	if !actor.IsAdmin() {
		return ErrForbidden
	}
	err := kit.InTx(ctx, s.pool, s.q, func(db *q.Queries) error {
		n, err := db.RevokeInvite(ctx, id)
		if err != nil || n == 0 {
			return err
		}
		return db.CancelInviteEmails(ctx, &id)
	})
	if err != nil {
		return fmt.Errorf("revoke invite: %w", err)
	}
	return nil
}

// InviteDetails is what the accept page shows before anyone signs in.
type InviteDetails struct {
	Email     string
	Role      Role
	ExpiresAt time.Time
}

// InviteDetails reads an invite by its token. Unknown, used, revoked and
// expired invites all return ErrInviteInvalid.
func (s *Service) InviteDetails(ctx context.Context, token string) (InviteDetails, error) {
	inv, err := s.q.GetInvite(ctx, auth.HashSecret(token))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !s.inviteUsable(inv)) {
		return InviteDetails{}, ErrInviteInvalid
	}
	if err != nil {
		return InviteDetails{}, fmt.Errorf("find invite: %w", err)
	}
	return InviteDetails{Email: deref(inv.Email), Role: Role(inv.Role), ExpiresAt: inv.ExpiresAt}, nil
}

// AcceptInvite creates the invited user and signs them in.
// Unknown, used, revoked and expired invites all return ErrInviteInvalid.
func (s *Service) AcceptInvite(ctx context.Context, token, name, email, password string) (User, string, error) {
	name, err := validateText("name", name)
	if err != nil {
		return User{}, "", err
	}
	email, err = validateEmail(email)
	if err != nil {
		return User{}, "", err
	}
	// Cheap check first, so a random token costs no password hash.
	pre, err := s.q.GetInvite(ctx, auth.HashSecret(token))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !s.inviteUsable(pre)) {
		return User{}, "", ErrInviteInvalid
	}
	if err != nil {
		return User{}, "", fmt.Errorf("find invite: %w", err)
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return User{}, "", err
	}

	var user User
	var session string
	err = s.inTx(ctx, func(tx *q.Queries) error {
		inv, err := tx.GetInviteForUpdate(ctx, auth.HashSecret(token))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInviteInvalid
		}
		if err != nil {
			return err
		}
		if !s.inviteUsable(inv) {
			return ErrInviteInvalid
		}
		// The creator must still be allowed to issue this invite.
		creator, err := tx.GetUserByID(ctx, inv.CreatedBy)
		if err != nil {
			return err
		}
		if !canInvite(toUser(creator), Role(inv.Role)) {
			return ErrInviteInvalid
		}
		ws, err := tx.GetWorkspace(ctx)
		if err != nil {
			return err
		}
		u, err := tx.CreateUser(ctx, q.CreateUserParams{
			WorkspaceID: ws.ID, Email: email, Name: name, PasswordHash: hash, Role: inv.Role,
		})
		if isUniqueViolation(err, "users_email_lower") {
			return kit.Input("email", kit.ReasonTaken, "this email is already used")
		}
		if err != nil {
			return err
		}
		if err := tx.MarkInviteUsed(ctx, q.MarkInviteUsedParams{ID: inv.ID, UsedBy: &u.ID, Now: s.now()}); err != nil {
			return err
		}
		// An invited Admin sees every project from the start.
		if err := s.notifyAccess(ctx, tx); err != nil {
			return err
		}
		user = toUser(u)
		session, err = s.newSession(ctx, tx, u.ID)
		return err
	})
	var ie *InputError
	if errors.Is(err, ErrInviteInvalid) || errors.Is(err, ErrBusy) || errors.As(err, &ie) {
		return User{}, "", err
	}
	if err != nil {
		return User{}, "", fmt.Errorf("accept invite: %w", err)
	}
	return user, session, nil
}

func (s *Service) inviteUsable(inv q.Invite) bool {
	return inv.UsedAt == nil && inv.RevokedAt == nil && inv.ExpiresAt.After(s.now())
}
