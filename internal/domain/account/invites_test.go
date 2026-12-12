package account_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/store/q"
)

var memberSeq atomic.Int64

func tokenFromURL(t *testing.T, url string) string {
	t.Helper()
	const prefix = "http://yalkos.test/invite/"
	if !strings.HasPrefix(url, prefix) {
		t.Fatalf("invite URL %q lacks prefix %q", url, prefix)
	}
	return strings.TrimPrefix(url, prefix)
}

// addMember invites a user with role through actor and accepts the invite.
func (e env) addMember(t *testing.T, actor account.User, role account.Role) (account.User, string) {
	t.Helper()
	ctx := context.Background()
	inv, err := e.svc.CreateInvite(ctx, actor, role, 7, "")
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	email := fmt.Sprintf("m%d@example.com", memberSeq.Add(1))
	u, tok, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, inv.URL), "Member", email, "member-password")
	if err != nil {
		t.Fatalf("AcceptInvite: %v", err)
	}
	return u, tok
}

func TestInvitePermissions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	admin, _ := e.addMember(t, owner, account.RoleAdmin)
	member, _ := e.addMember(t, owner, account.RoleMember)

	if _, err := e.svc.CreateInvite(ctx, member, account.RoleMember, 7, ""); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("member invites: err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.CreateInvite(ctx, admin, account.RoleAdmin, 7, ""); !errors.Is(err, account.ErrForbidden) {
		t.Errorf("admin invites admin: err = %v, want ErrForbidden", err)
	}
	if _, err := e.svc.CreateInvite(ctx, admin, account.RoleMember, 7, ""); err != nil {
		t.Errorf("admin invites member: %v", err)
	}
	if _, err := e.svc.CreateInvite(ctx, owner, account.RoleAdmin, 7, ""); err != nil {
		t.Errorf("owner invites admin: %v", err)
	}
	for _, days := range []int{0, 31} {
		_, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, days, "")
		var ie *account.InputError
		if !errors.As(err, &ie) || ie.Field != "expiresInDays" {
			t.Errorf("days=%d: err = %v, want InputError{expiresInDays}", days, err)
		}
	}
}

func TestInviteURL(t *testing.T) {
	e := newEnv(t)
	owner, _ := e.setupOwner(t)
	inv, err := e.svc.CreateInvite(context.Background(), owner, account.RoleMember, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(tokenFromURL(t, inv.URL))
	if err != nil || len(raw) != 32 {
		t.Errorf("token decodes to %d bytes (err %v), want 32", len(raw), err)
	}
	if got := inv.ExpiresAt.Sub(inv.CreatedAt).Round(time.Hour); got != 7*24*time.Hour {
		t.Errorf("expiry = %v, want 7 days", got)
	}
}

func TestAcceptInvite(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	inv, _ := e.svc.CreateInvite(ctx, owner, account.RoleAdmin, 7, "")
	tok := tokenFromURL(t, inv.URL)

	u, session, err := e.svc.AcceptInvite(ctx, tok, "Ann", "ann@example.com", "ann-password")
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != account.RoleAdmin {
		t.Errorf("role = %s, want admin", u.Role)
	}
	if got, err := e.svc.UserBySession(ctx, session); err != nil || got.ID != u.ID {
		t.Errorf("session of new user: %+v, %v", got, err)
	}
	if _, _, err := e.svc.AcceptInvite(ctx, tok, "Bob", "bob@example.com", "bob-password"); !errors.Is(err, account.ErrInviteInvalid) {
		t.Errorf("second accept: err = %v, want ErrInviteInvalid", err)
	}
	if _, _, err := e.svc.AcceptInvite(ctx, "not-a-token", "Bob", "bob@example.com", "bob-password"); !errors.Is(err, account.ErrInviteInvalid) {
		t.Errorf("unknown token: err = %v, want ErrInviteInvalid", err)
	}
}

func TestAcceptInviteExpired(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	inv, _ := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "")
	e.clock.add(8 * 24 * time.Hour)
	if _, _, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, inv.URL), "Ann", "ann@example.com", "ann-password"); !errors.Is(err, account.ErrInviteInvalid) {
		t.Errorf("err = %v, want ErrInviteInvalid", err)
	}
}

func TestAcceptInviteConcurrent(t *testing.T) {
	e := newEnv(t)
	owner, _ := e.setupOwner(t)
	inv, _ := e.svc.CreateInvite(context.Background(), owner, account.RoleMember, 7, "")
	tok := tokenFromURL(t, inv.URL)
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range errs {
		wg.Go(func() {
			_, _, errs[i] = e.svc.AcceptInvite(context.Background(), tok, "N", fmt.Sprintf("c%d@example.com", i), "same-password")
		})
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, account.ErrInviteInvalid):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("%d accepts succeeded, want 1", ok)
	}
}

func TestAcceptInviteDuplicateEmail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	inv, _ := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "")
	_, _, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, inv.URL), "Dup", strings.ToUpper(ownerEmail), "dup-password")
	var ie *account.InputError
	if !errors.As(err, &ie) || ie.Field != "email" {
		t.Fatalf("err = %v, want InputError{email}", err)
	}
	// The invite stays usable after a validation failure.
	if _, _, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, inv.URL), "Ok", "ok@example.com", "ok-password"); err != nil {
		t.Errorf("retry with a free email: %v", err)
	}
}

func TestRevokeInvite(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	inv, _ := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "")
	if err := e.svc.RevokeInvite(ctx, owner, inv.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, inv.URL), "A", "a@example.com", "a-password"); !errors.Is(err, account.ErrInviteInvalid) {
		t.Errorf("err = %v, want ErrInviteInvalid", err)
	}
	list, err := e.svc.ListInvites(ctx, owner)
	if err != nil || len(list) != 0 {
		t.Errorf("ListInvites = %v, %v; want empty", list, err)
	}
}

func TestAcceptInviteBogusTokenNoHash(t *testing.T) {
	e := newEnv(t)
	e.setupOwner(t)
	before := auth.Derivations()
	if _, _, err := e.svc.AcceptInvite(context.Background(), "bogus-token", "N", "n@example.com", "some-password"); !errors.Is(err, account.ErrInviteInvalid) {
		t.Fatalf("err = %v, want ErrInviteInvalid", err)
	}
	if after := auth.Derivations(); after != before {
		t.Errorf("bogus token cost %d password hashes, want 0", after-before)
	}
}

// Invites stop working when their creator may no longer issue them.
func TestInviteOfDisabledOrDemotedCreator(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)

	admin, _ := e.addMember(t, owner, account.RoleAdmin)
	inv1, _ := e.svc.CreateInvite(ctx, admin, account.RoleMember, 30, "")
	if err := e.svc.SetMemberDisabled(ctx, owner, admin.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, inv1.URL), "X", "x@example.com", "x-password"); !errors.Is(err, account.ErrInviteInvalid) {
		t.Errorf("invite of disabled admin: err = %v, want ErrInviteInvalid", err)
	}

	admin2, _ := e.addMember(t, owner, account.RoleAdmin)
	inv2, _ := e.svc.CreateInvite(ctx, admin2, account.RoleMember, 30, "")
	if err := e.svc.UpdateMemberRole(ctx, owner, admin2.ID, account.RoleMember); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, inv2.URL), "Y", "y@example.com", "y-password"); !errors.Is(err, account.ErrInviteInvalid) {
		t.Errorf("invite of demoted admin: err = %v, want ErrInviteInvalid", err)
	}
	if list, _ := e.svc.ListInvites(ctx, owner); len(list) != 0 {
		t.Errorf("invites of disabled/demoted creators still listed: %d", len(list))
	}
}

// fakeMailer records what CreateInvite queues; err, when set, fails Queue.
type fakeMailer struct {
	mu      sync.Mutex
	enabled bool
	err     error
	queued  []email.Outgoing
}

func (f *fakeMailer) Enabled() bool { return f.enabled }

func (f *fakeMailer) Queue(_ context.Context, _ pgx.Tx, _ *q.Queries, o email.Outgoing) (bool, error) {
	if !f.enabled {
		return false, nil
	}
	if f.err != nil {
		return false, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued = append(f.queued, o)
	return true, nil
}

// withMailer turns email on with a fake mailer.
func (e env) withMailer() *fakeMailer {
	m := &fakeMailer{enabled: true}
	e.svc.SetMailer(m)
	return m
}

// nopSender accepts every message.
type nopSender struct{}

func (nopSender) Send(context.Context, mail.Message) error { return nil }

// withEmailService turns email on with the real outbox; jobs are only queued.
func (e env) withEmailService(t *testing.T) {
	t.Helper()
	svc := email.New(e.pool, email.Options{Sender: nopSender{}, BaseURL: "http://yalkos.test", Now: e.clock.now})
	queue, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetQueue(queue)
	e.svc.SetMailer(svc)
}

type storedEmail struct {
	status             string
	bodyText, bodyHTML *string
}

func (e env) inviteEmails(t *testing.T, inviteID uuid.UUID) []storedEmail {
	t.Helper()
	rows, err := e.pool.Query(context.Background(),
		`SELECT status, body_text, body_html FROM email_messages WHERE invite_id = $1`, inviteID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (storedEmail, error) {
		var s storedEmail
		err := r.Scan(&s.status, &s.bodyText, &s.bodyHTML)
		return s, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestInviteWithEmailQueues(t *testing.T) {
	e := newEnv(t)
	owner, _ := e.setupOwner(t)
	m := e.withMailer()
	if !e.svc.EmailEnabled() {
		t.Fatal("EmailEnabled = false with a mailer on")
	}
	inv, err := e.svc.CreateInvite(context.Background(), owner, account.RoleMember, 7, "new@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !inv.EmailQueued || inv.Email != "new@example.com" || inv.EmailStatus != "pending" {
		t.Errorf("invite = %+v, want email queued (pending) to new@example.com", inv)
	}
	if len(m.queued) != 1 {
		t.Fatalf("queued %d emails, want 1", len(m.queued))
	}
	o := m.queued[0]
	if o.Kind != mail.KindInvite || o.Message.To != "new@example.com" || o.InviteID == nil || *o.InviteID != inv.ID || o.PasswordResetID != nil {
		t.Errorf("outgoing = %+v", o)
	}
	if !strings.Contains(o.Message.Text, inv.URL) || !strings.Contains(o.Message.Text, owner.Name) {
		t.Errorf("text lacks the link or the inviter:\n%s", o.Message.Text)
	}
}

func TestInviteEmailWithoutSMTP(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	if e.svc.EmailEnabled() {
		t.Fatal("EmailEnabled = true without a mailer")
	}
	inv, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, " new@example.com ")
	if err != nil {
		t.Fatal(err)
	}
	if inv.EmailQueued {
		t.Error("EmailQueued = true without a mailer")
	}
	list, err := e.svc.ListInvites(ctx, owner)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListInvites = %v, %v", list, err)
	}
	if list[0].Email != "new@example.com" || list[0].EmailStatus != "" {
		t.Errorf("listed invite = %+v, want email new@example.com and no status", list[0])
	}

	// A mailer that is off queues nothing either.
	e.svc.SetMailer(&fakeMailer{})
	if inv, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "other@example.com"); err != nil || inv.EmailQueued {
		t.Errorf("mailer off: %+v, %v", inv, err)
	}
}

func TestInviteEmailTaken(t *testing.T) {
	e := newEnv(t)
	owner, _ := e.setupOwner(t)
	m := e.withMailer()
	_, err := e.svc.CreateInvite(context.Background(), owner, account.RoleMember, 7, strings.ToUpper(ownerEmail))
	var ie *account.InputError
	if !errors.As(err, &ie) || ie.Field != "email" || ie.Reason != kit.ReasonTaken {
		t.Fatalf("err = %v, want InputError{email, taken}", err)
	}
	if len(m.queued) != 0 {
		t.Errorf("queued %d emails, want 0", len(m.queued))
	}
}

// An address with a display name is stored bare, and the taken check looks
// at the bare address; a list of addresses is refused.
func TestInviteEmailDisplayName(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	m := e.withMailer()
	_, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "Owner <"+ownerEmail+">")
	var ie *account.InputError
	if !errors.As(err, &ie) || ie.Field != "email" || ie.Reason != kit.ReasonTaken {
		t.Fatalf("taken address with a name: err = %v, want InputError{email, taken}", err)
	}
	inv, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "Bob <new@example.com>")
	if err != nil {
		t.Fatal(err)
	}
	if inv.Email != "new@example.com" {
		t.Errorf("invite email = %q, want new@example.com", inv.Email)
	}
	if len(m.queued) != 1 || m.queued[0].Message.To != "new@example.com" {
		t.Fatalf("queued = %+v, want one email to new@example.com", m.queued)
	}
	list, err := e.svc.ListInvites(ctx, owner)
	if err != nil || len(list) != 1 || list[0].Email != "new@example.com" {
		t.Fatalf("ListInvites = %+v, %v; want one invite to new@example.com", list, err)
	}
	// A quoted local part with a space parses, but its bare form cannot be sent.
	for _, addr := range []string{"a@example.com, b@example.com", "Bob <bob@example.com> extra", `"a b"@example.com`} {
		_, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, addr)
		if !errors.As(err, &ie) || ie.Field != "email" || ie.Reason != kit.ReasonInvalidFormat {
			t.Errorf("%q: err = %v, want InputError{email, invalid_format}", addr, err)
		}
	}
}

func TestInviteEmailInvalid(t *testing.T) {
	e := newEnv(t)
	owner, _ := e.setupOwner(t)
	_, err := e.svc.CreateInvite(context.Background(), owner, account.RoleMember, 7, "nope")
	var ie *account.InputError
	if !errors.As(err, &ie) || ie.Field != "email" || ie.Reason != kit.ReasonInvalidFormat {
		t.Fatalf("err = %v, want InputError{email, invalid_format}", err)
	}
}

func TestInviteQueueFailureRollsBack(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	m := e.withMailer()
	m.err = errors.New("queue down")
	if _, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "new@example.com"); err == nil {
		t.Fatal("CreateInvite succeeded with a failing queue")
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM invites`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d invites stored, want 0", n)
	}
}

func TestRevokeCancelsInviteEmail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	e.withEmailService(t)
	inv, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "new@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !inv.EmailQueued {
		t.Fatal("EmailQueued = false with email on")
	}
	if got := e.inviteEmails(t, inv.ID); len(got) != 1 || got[0].status != "pending" || got[0].bodyText == nil {
		t.Fatalf("stored emails = %+v, want one pending with a body", got)
	}
	if err := e.svc.RevokeInvite(ctx, owner, inv.ID); err != nil {
		t.Fatal(err)
	}
	got := e.inviteEmails(t, inv.ID)
	if len(got) != 1 || got[0].status != "canceled" || got[0].bodyText != nil || got[0].bodyHTML != nil {
		t.Errorf("after revoke: %+v, want one canceled without bodies", got)
	}
}

// Disabling or demoting a user revokes their invites and cancels the emails.
func TestDisableCancelsInviteEmails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	admin, _ := e.addMember(t, owner, account.RoleAdmin)
	admin2, _ := e.addMember(t, owner, account.RoleAdmin)
	e.withEmailService(t)
	inv1, err := e.svc.CreateInvite(ctx, admin, account.RoleMember, 7, "one@example.com")
	if err != nil {
		t.Fatal(err)
	}
	inv2, err := e.svc.CreateInvite(ctx, admin2, account.RoleMember, 7, "two@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetMemberDisabled(ctx, owner, admin.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.UpdateMemberRole(ctx, owner, admin2.ID, account.RoleMember); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{inv1.ID, inv2.ID} {
		if got := e.inviteEmails(t, id); len(got) != 1 || got[0].status != "canceled" {
			t.Errorf("invite %s emails = %+v, want one canceled", id, got)
		}
	}
}

func TestInviteListEmailStatus(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	e.withEmailService(t)
	inv, err := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "new@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		status, lastError     string
		wantStatus, wantError string
	}{
		{"pending", "", "pending", ""},
		{"retrying", "421 try later", "pending", ""},
		{"sent", "", "sent", ""},
		{"failed", "550 no such user", "failed", "550 no such user"},
	} {
		if _, err := e.pool.Exec(ctx, `UPDATE email_messages SET status = $2, last_error = NULLIF($3, '') WHERE invite_id = $1`,
			inv.ID, c.status, c.lastError); err != nil {
			t.Fatal(err)
		}
		list, err := e.svc.ListInvites(ctx, owner)
		if err != nil || len(list) != 1 {
			t.Fatalf("ListInvites = %v, %v", list, err)
		}
		if got := list[0]; got.Email != "new@example.com" || got.EmailStatus != c.wantStatus || got.EmailError != c.wantError {
			t.Errorf("status %s: listed %+v, want %s / %q", c.status, got, c.wantStatus, c.wantError)
		}
	}
}

func TestEmailStatusOf(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "pending": "pending", "retrying": "pending", "sent": "sent", "failed": "failed", "canceled": "",
	} {
		if got := account.EmailStatusOf(in); got != want {
			t.Errorf("EmailStatusOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInviteDetails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	owner, _ := e.setupOwner(t)
	inv, err := e.svc.CreateInvite(ctx, owner, account.RoleAdmin, 7, "new@example.com")
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.svc.InviteDetails(ctx, tokenFromURL(t, inv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if d.Email != "new@example.com" || d.Role != account.RoleAdmin || !d.ExpiresAt.Equal(inv.ExpiresAt) {
		t.Errorf("details = %+v, want new@example.com, admin, %v", d, inv.ExpiresAt)
	}

	invalid := func(name, token string) {
		t.Helper()
		if _, err := e.svc.InviteDetails(ctx, token); !errors.Is(err, account.ErrInviteInvalid) {
			t.Errorf("%s: err = %v, want ErrInviteInvalid", name, err)
		}
	}
	invalid("unknown", "not-a-token")

	revoked, _ := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "")
	if err := e.svc.RevokeInvite(ctx, owner, revoked.ID); err != nil {
		t.Fatal(err)
	}
	invalid("revoked", tokenFromURL(t, revoked.URL))

	used, _ := e.svc.CreateInvite(ctx, owner, account.RoleMember, 7, "")
	if _, _, err := e.svc.AcceptInvite(ctx, tokenFromURL(t, used.URL), "U", "used@example.com", "used-password"); err != nil {
		t.Fatal(err)
	}
	invalid("used", tokenFromURL(t, used.URL))

	e.clock.add(8 * 24 * time.Hour)
	invalid("expired", tokenFromURL(t, inv.URL))
}
