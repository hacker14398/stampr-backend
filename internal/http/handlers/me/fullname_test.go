package me_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/hacker14398/stampr-backend/internal/auth/session"
	"github.com/hacker14398/stampr-backend/internal/domain"
	"github.com/hacker14398/stampr-backend/internal/http/handlers/me"
	"github.com/hacker14398/stampr-backend/internal/profile"
	"github.com/hacker14398/stampr-backend/internal/repo"
	"github.com/hacker14398/stampr-backend/internal/weblink"
)

// memAccounts is an in-memory repo.AccountRepo holding one account.
type memAccounts struct {
	acct        *domain.Account
	nameUpdates int
}

func (m *memAccounts) get(id uuid.UUID) (*domain.Account, error) {
	if m.acct == nil || m.acct.ID != id {
		return nil, repo.ErrNotFound
	}
	cp := *m.acct
	return &cp, nil
}
func (m *memAccounts) Create(context.Context, *domain.Account) error { return nil }
func (m *memAccounts) GetByID(_ context.Context, id uuid.UUID) (*domain.Account, error) {
	return m.get(id)
}
func (m *memAccounts) GetByEmail(context.Context, string) (*domain.Account, error) {
	return nil, repo.ErrNotFound
}
func (m *memAccounts) GetByPhone(context.Context, string) (*domain.Account, error) {
	return nil, repo.ErrNotFound
}
func (m *memAccounts) TouchLastLogin(context.Context, uuid.UUID, time.Time) error { return nil }
func (m *memAccounts) UpdatePassword(context.Context, uuid.UUID, string) error    { return nil }
func (m *memAccounts) MarkPhoneVerified(context.Context, uuid.UUID, time.Time) (*domain.Account, error) {
	return nil, nil
}
func (m *memAccounts) UpdateEmail(context.Context, uuid.UUID, string, time.Time) error { return nil }
func (m *memAccounts) UpdateBusinessAddress(context.Context, uuid.UUID, map[string]any) error {
	return nil
}
func (m *memAccounts) UpdateFullName(_ context.Context, _ uuid.UUID, name *string) error {
	m.nameUpdates++
	m.acct.FullName = name
	return nil
}

// memTokens is an in-memory repo.EmailVerificationTokenRepo with the same
// "active" rule as Postgres: unconsumed, unexpired, newest first.
type memTokens struct {
	rows []domain.EmailVerificationToken
	err  error // returned by GetActiveForAccount when set
}

func (m *memTokens) Create(_ context.Context, t *domain.EmailVerificationToken) error {
	t.ID, t.CreatedAt = uuid.New(), time.Now()
	m.rows = append(m.rows, *t)
	return nil
}
func (m *memTokens) GetActiveByHash(context.Context, string) (*domain.EmailVerificationToken, error) {
	return nil, repo.ErrNotFound
}
func (m *memTokens) GetActiveForAccount(_ context.Context, id uuid.UUID) (*domain.EmailVerificationToken, error) {
	if m.err != nil {
		return nil, m.err
	}
	for i := len(m.rows) - 1; i >= 0; i-- {
		t := m.rows[i]
		if t.AccountID == id && t.ConsumedAt == nil && t.ExpiresAt.After(time.Now()) {
			return &t, nil
		}
	}
	return nil, repo.ErrNotFound
}
func (m *memTokens) Consume(context.Context, uuid.UUID, time.Time) error { return nil }
func (m *memTokens) InvalidateForAccount(context.Context, uuid.UUID, time.Time) error {
	return nil
}

func newMe(acct *domain.Account) (*me.Handler, *memAccounts) {
	h, accounts, _ := newMeWithTokens(acct)
	return h, accounts
}

func newMeWithTokens(acct *domain.Account) (*me.Handler, *memAccounts, *memTokens) {
	accounts := &memAccounts{acct: acct}
	tokens := &memTokens{}
	// Full-name edits and GET /me never mail anything, so no mailer.
	svc := profile.NewService(accounts, tokens, nil, "no-reply@example.com", weblink.New("http://localhost:3000"))
	return me.NewHandler(accounts, svc), accounts, tokens
}

func asAccount(req *http.Request, id uuid.UUID) *http.Request {
	return req.WithContext(session.WithSession(req.Context(), &session.Session{ID: "tl_x", AccountID: id, Mode: session.ModeBearer}))
}

func meBody(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return m
}

func individual(name *string) *domain.Account {
	return &domain.Account{ID: uuid.New(), AccountType: domain.AccountTypeIndividual, Email: "asha.v@example.com", Phone: "+919876543210", FullName: name, CreatedAt: time.Now()}
}

func business(name *string) *domain.Account {
	legal := "Acme Travels Pvt Ltd"
	return &domain.Account{ID: uuid.New(), AccountType: domain.AccountTypeBusiness, Email: "ops@acme.in", Phone: "+919876543211", FullName: name, BusinessLegalName: &legal, CreatedAt: time.Now()}
}

func TestGetMeFullNameAndDisplayName(t *testing.T) {
	name := "Asha Rani Verma"
	cases := []struct {
		acct     *domain.Account
		fullName any
		display  string
	}{
		{individual(&name), "Asha Rani Verma", "Asha"},
		{individual(nil), nil, "asha.v"}, // pre-Phase-1 account: email local part
		{business(nil), nil, "Acme Travels Pvt Ltd"},
	}
	for _, tc := range cases {
		h, _ := newMe(tc.acct)
		rr := httptest.NewRecorder()
		h.Get(rr, asAccount(httptest.NewRequest(http.MethodGet, "/me", nil), tc.acct.ID))
		if rr.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
		}
		body := meBody(t, rr)
		if v, ok := body["full_name"]; !ok || v != tc.fullName {
			t.Fatalf("full_name %v (present %v), want %v", v, ok, tc.fullName)
		}
		if body["display_name"] != tc.display {
			t.Fatalf("display_name %v, want %q", body["display_name"], tc.display)
		}
	}
}

func patchMe(h *me.Handler, id uuid.UUID, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.Patch(rr, asAccount(httptest.NewRequest(http.MethodPatch, "/me", strings.NewReader(body)), id))
	return rr
}

func TestPatchFullName(t *testing.T) {
	t.Run("individual renames (trimmed)", func(t *testing.T) {
		old := "Asha Verma"
		acct := individual(&old)
		h, accounts := newMe(acct)
		rr := patchMe(h, acct.ID, `{"full_name":"  Neha  Sharma "}`)
		if rr.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
		}
		body := meBody(t, rr)
		if body["full_name"] != "Neha  Sharma" || body["display_name"] != "Neha" || body["email_change_pending"] != false {
			t.Fatalf("body %v", body)
		}
		if accounts.nameUpdates != 1 {
			t.Fatalf("writes %d", accounts.nameUpdates)
		}
	})

	for _, clear := range []string{`null`, `""`, `"   "`} {
		t.Run("individual cannot clear with "+clear, func(t *testing.T) {
			old := "Asha Verma"
			acct := individual(&old)
			h, accounts := newMe(acct)
			rr := patchMe(h, acct.ID, `{"full_name":`+clear+`}`)
			if rr.Code != http.StatusBadRequest || errorCode(t, rr) != "validation_failed" || accounts.nameUpdates != 0 {
				t.Fatalf("status %d writes %d", rr.Code, accounts.nameUpdates)
			}
		})
	}

	t.Run("business can clear", func(t *testing.T) {
		old := "Ravi Kumar"
		acct := business(&old)
		h, _ := newMe(acct)
		rr := patchMe(h, acct.ID, `{"full_name":null}`)
		if rr.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
		}
		body := meBody(t, rr)
		if body["full_name"] != nil || body["display_name"] != "Acme Travels Pvt Ltd" {
			t.Fatalf("body %v", body)
		}
	})

	for name, body := range map[string]string{
		"too long":   `{"full_name":"` + strings.Repeat("a", 101) + `"}`,
		"not string": `{"full_name":42}`,
		"line break": `{"full_name":"Asha\nVerma"}`,
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			old := "Asha Verma"
			acct := individual(&old)
			h, accounts := newMe(acct)
			rr := patchMe(h, acct.ID, body)
			if rr.Code != http.StatusBadRequest || accounts.nameUpdates != 0 {
				t.Fatalf("status %d writes %d: %s", rr.Code, accounts.nameUpdates, rr.Body.String())
			}
		})
	}
}
