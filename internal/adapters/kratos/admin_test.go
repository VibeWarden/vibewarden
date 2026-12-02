package kratos_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/vibewarden/vibewarden/internal/adapters/kratos"
	"github.com/vibewarden/vibewarden/internal/domain/user"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// identityFixture returns a minimal Kratos admin identity JSON payload.
func identityFixture(id, email, state string) map[string]any {
	return map[string]any{
		"id":         id,
		"state":      state,
		"created_at": "2026-03-20T10:00:00Z",
		"traits": map[string]any{
			"email": email,
		},
	}
}

func TestAdminAdapter_ListUsers_Success(t *testing.T) {
	fixtures := []map[string]any{
		identityFixture("id-001", "alice@example.com", "active"),
		identityFixture("id-002", "bob@example.com", "inactive"),
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/admin/identities" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fixtures)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	result, err := adapter.ListUsers(context.Background(), ports.Pagination{Page: 1, PerPage: 10})

	if err != nil {
		t.Fatalf("ListUsers() error = %v, want nil", err)
	}
	if len(result.Users) != 2 {
		t.Fatalf("len(Users) = %d, want 2", len(result.Users))
	}
	if result.Users[0].Email != "alice@example.com" {
		t.Errorf("Users[0].Email = %q, want %q", result.Users[0].Email, "alice@example.com")
	}
	if result.Users[0].Status != user.StatusActive {
		t.Errorf("Users[0].Status = %q, want %q", result.Users[0].Status, user.StatusActive)
	}
	if result.Users[1].Status != user.StatusInactive {
		t.Errorf("Users[1].Status = %q, want %q", result.Users[1].Status, user.StatusInactive)
	}
}

func TestAdminAdapter_ListUsers_DefaultPagination(t *testing.T) {
	// Verify that zero-value pagination sends page=0 (Kratos v25+ 0-indexed)
	// and per_page=25 to the Kratos API.
	var gotPage, gotPerPage string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPage = r.URL.Query().Get("page")
		gotPerPage = r.URL.Query().Get("per_page")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{})
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	_, err := adapter.ListUsers(context.Background(), ports.Pagination{})
	if err != nil {
		t.Fatalf("ListUsers() error = %v", err)
	}
	// Kratos v25+ uses 0-indexed pages; Pagination.Page=1 (normalised default) maps to page=0.
	if gotPage != "0" {
		t.Errorf("page = %q, want %q", gotPage, "0")
	}
	if gotPerPage != "25" {
		t.Errorf("per_page = %q, want %q", gotPerPage, "25")
	}
}

// TestAdminAdapter_ListUsers_PageOffset verifies the 0-indexed page translation
// for several explicit page values. Caller-facing Page=N must produce Kratos
// wire value page=N-1. This prevents a regression that reintroduces page=page.
func TestAdminAdapter_ListUsers_PageOffset(t *testing.T) {
	tests := []struct {
		name        string
		callerPage  int
		callerPer   int
		wantPage    string
		wantPerPage string
	}{
		{"page 1 → wire 0", 1, 10, "0", "10"},
		{"page 2 → wire 1", 2, 10, "1", "10"},
		{"page 5 → wire 4", 5, 25, "4", "25"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPage, gotPerPage string

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPage = r.URL.Query().Get("page")
				gotPerPage = r.URL.Query().Get("per_page")
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			}))
			defer srv.Close()

			adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
			_, err := adapter.ListUsers(context.Background(), ports.Pagination{Page: tt.callerPage, PerPage: tt.callerPer})
			if err != nil {
				t.Fatalf("ListUsers() error = %v", err)
			}
			if gotPage != tt.wantPage {
				t.Errorf("page = %q, want %q (caller Page=%d should map to wire page=%s)", gotPage, tt.wantPage, tt.callerPage, tt.wantPage)
			}
			if gotPerPage != tt.wantPerPage {
				t.Errorf("per_page = %q, want %q", gotPerPage, tt.wantPerPage)
			}
		})
	}
}

func TestAdminAdapter_ListUsers_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	_, err := adapter.ListUsers(context.Background(), ports.Pagination{Page: 1, PerPage: 10})

	if !errors.Is(err, ports.ErrAdminUnavailable) {
		t.Errorf("ListUsers() on 500 error = %v, want ErrAdminUnavailable", err)
	}
}

func TestAdminAdapter_ListUsers_NetworkError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() //nolint:errcheck

	adapter := kratos.NewAdminAdapter("http://"+addr, 0, newTestLogger())
	_, err = adapter.ListUsers(context.Background(), ports.Pagination{Page: 1, PerPage: 10})

	if !errors.Is(err, ports.ErrAdminUnavailable) {
		t.Errorf("ListUsers() network error = %v, want ErrAdminUnavailable", err)
	}
}

func TestAdminAdapter_GetUser_Success(t *testing.T) {
	const identityID = "a1b2c3d4-e5f6-7890-abcd-ef1234567890"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/admin/identities/"+identityID {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(identityFixture(identityID, "carol@example.com", "active"))
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	u, err := adapter.GetUser(context.Background(), identityID)

	if err != nil {
		t.Fatalf("GetUser() error = %v, want nil", err)
	}
	if u.ID != identityID {
		t.Errorf("ID = %q, want %q", u.ID, identityID)
	}
	if u.Email != "carol@example.com" {
		t.Errorf("Email = %q, want %q", u.Email, "carol@example.com")
	}
	if u.Status != user.StatusActive {
		t.Errorf("Status = %q, want %q", u.Status, user.StatusActive)
	}
}

func TestAdminAdapter_GetUser_NotFound(t *testing.T) {
	const identityID = "a1b2c3d4-e5f6-7890-abcd-ef1234567890"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	_, err := adapter.GetUser(context.Background(), identityID)

	if !errors.Is(err, ports.ErrUserNotFound) {
		t.Errorf("GetUser() on 404 error = %v, want ErrUserNotFound", err)
	}
}

// TestAdminAdapter_GetUser_InvalidUUID_NoLongerValidatedByAdapter verifies that
// UUID validation is not performed by the adapter — it is the HTTP handler's
// responsibility (see internal/adapters/http/validation.go). The adapter passes
// the id directly to the Kratos API which returns 404 for unknown identities.
func TestAdminAdapter_GetUser_InvalidUUID_NoLongerValidatedByAdapter(t *testing.T) {
	// The adapter must NOT return ErrInvalidUUID — it delegates that
	// responsibility to the caller (HTTP handler via ValidateUUID).
	adapter := kratos.NewAdminAdapter("http://localhost:4434", 0, newTestLogger())
	_, err := adapter.GetUser(context.Background(), "not-a-uuid")
	if errors.Is(err, ports.ErrInvalidUUID) {
		t.Errorf("GetUser() should not return ErrInvalidUUID — validation is the HTTP layer's responsibility")
	}
}

func TestAdminAdapter_GetUser_ServerError(t *testing.T) {
	const identityID = "a1b2c3d4-e5f6-7890-abcd-ef1234567890"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	_, err := adapter.GetUser(context.Background(), identityID)

	if !errors.Is(err, ports.ErrAdminUnavailable) {
		t.Errorf("GetUser() on 500 error = %v, want ErrAdminUnavailable", err)
	}
}

func TestAdminAdapter_InviteUser_Success(t *testing.T) {
	const newID = "b1b2c3d4-e5f6-7890-abcd-ef1234567891"
	const wantLink = "https://kratos.example.com/self-service/recovery?token=abc123"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/admin/identities":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(identityFixture(newID, "new@example.com", "active"))

		case r.Method == http.MethodPost && r.URL.Path == "/admin/recovery/code":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"recovery_link": wantLink, "recovery_code": "123456"})

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	result, err := adapter.InviteUser(context.Background(), "new@example.com")

	if err != nil {
		t.Fatalf("InviteUser() error = %v, want nil", err)
	}
	if result.User.ID != newID {
		t.Errorf("User.ID = %q, want %q", result.User.ID, newID)
	}
	if result.User.Email != "new@example.com" {
		t.Errorf("User.Email = %q, want %q", result.User.Email, "new@example.com")
	}
	if result.RecoveryLink != wantLink {
		t.Errorf("RecoveryLink = %q, want %q", result.RecoveryLink, wantLink)
	}
}

func TestAdminAdapter_InviteUser_RecoveryLinkFailureIsNonFatal(t *testing.T) {
	// The recovery-link endpoint fails — InviteUser should still succeed,
	// returning the user with an empty RecoveryLink.
	const newID = "b1b2c3d4-e5f6-7890-abcd-ef1234567892"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/admin/identities":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(identityFixture(newID, "fragile@example.com", "active"))

		case r.Method == http.MethodPost && r.URL.Path == "/admin/recovery/code":
			w.WriteHeader(http.StatusInternalServerError)

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	result, err := adapter.InviteUser(context.Background(), "fragile@example.com")

	if err != nil {
		t.Fatalf("InviteUser() error = %v, want nil (recovery link failure should be non-fatal)", err)
	}
	if result.RecoveryLink != "" {
		t.Errorf("RecoveryLink = %q, want empty string when recovery fails", result.RecoveryLink)
	}
}

func TestAdminAdapter_InviteUser_AlreadyExists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	_, err := adapter.InviteUser(context.Background(), "existing@example.com")

	if !errors.Is(err, ports.ErrUserAlreadyExists) {
		t.Errorf("InviteUser() on 409 error = %v, want ErrUserAlreadyExists", err)
	}
}

// TestAdminAdapter_InviteUser_InvalidEmail_NoLongerValidatedByAdapter verifies
// that email validation is not performed by the adapter — it is the HTTP
// handler's responsibility (see internal/adapters/http/validation.go).
func TestAdminAdapter_InviteUser_InvalidEmail_NoLongerValidatedByAdapter(t *testing.T) {
	// The adapter must NOT return ErrInvalidEmail — it delegates that
	// responsibility to the caller (HTTP handler via ValidateEmail).
	adapter := kratos.NewAdminAdapter("http://localhost:4434", 0, newTestLogger())
	_, err := adapter.InviteUser(context.Background(), "notanemail")
	if errors.Is(err, ports.ErrInvalidEmail) {
		t.Errorf("InviteUser() should not return ErrInvalidEmail — validation is the HTTP layer's responsibility")
	}
}

func TestAdminAdapter_InviteUser_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	_, err := adapter.InviteUser(context.Background(), "ok@example.com")

	if !errors.Is(err, ports.ErrAdminUnavailable) {
		t.Errorf("InviteUser() on 500 error = %v, want ErrAdminUnavailable", err)
	}
}

func TestAdminAdapter_DeactivateUser_Success(t *testing.T) {
	const identityID = "c1b2c3d4-e5f6-7890-abcd-ef1234567890"

	var gotMethod, gotPath, gotContentType string
	var gotPatchOps []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotPatchOps)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(identityFixture(identityID, "dave@example.com", "inactive"))
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	err := adapter.DeactivateUser(context.Background(), identityID)

	if err != nil {
		t.Fatalf("DeactivateUser() error = %v, want nil", err)
	}
	if gotMethod != http.MethodPatch {
		t.Errorf("method = %q, want PATCH", gotMethod)
	}
	if gotPath != "/admin/identities/"+identityID {
		t.Errorf("path = %q, want /admin/identities/%s", gotPath, identityID)
	}
	if gotContentType != "application/json-patch+json" {
		t.Errorf("Content-Type = %q, want application/json-patch+json", gotContentType)
	}
	if len(gotPatchOps) != 1 {
		t.Fatalf("patch ops count = %d, want 1", len(gotPatchOps))
	}
	if gotPatchOps[0]["op"] != "replace" {
		t.Errorf("patch op = %q, want \"replace\"", gotPatchOps[0]["op"])
	}
	if gotPatchOps[0]["path"] != "/state" {
		t.Errorf("patch path = %q, want \"/state\"", gotPatchOps[0]["path"])
	}
	if gotPatchOps[0]["value"] != "inactive" {
		t.Errorf("patch value = %v, want \"inactive\"", gotPatchOps[0]["value"])
	}
}

func TestAdminAdapter_DeactivateUser_NotFound(t *testing.T) {
	const identityID = "d1b2c3d4-e5f6-7890-abcd-ef1234567890"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	err := adapter.DeactivateUser(context.Background(), identityID)

	if !errors.Is(err, ports.ErrUserNotFound) {
		t.Errorf("DeactivateUser() on 404 error = %v, want ErrUserNotFound", err)
	}
}

// TestAdminAdapter_DeactivateUser_InvalidUUID_NoLongerValidatedByAdapter verifies
// that UUID validation is not performed by the adapter — it is the HTTP
// handler's responsibility (see internal/adapters/http/validation.go).
func TestAdminAdapter_DeactivateUser_InvalidUUID_NoLongerValidatedByAdapter(t *testing.T) {
	// The adapter must NOT return ErrInvalidUUID — it delegates that
	// responsibility to the caller (HTTP handler via ValidateUUID).
	adapter := kratos.NewAdminAdapter("http://localhost:4434", 0, newTestLogger())
	err := adapter.DeactivateUser(context.Background(), "not-a-uuid")
	if errors.Is(err, ports.ErrInvalidUUID) {
		t.Errorf("DeactivateUser() should not return ErrInvalidUUID — validation is the HTTP layer's responsibility")
	}
}

func TestAdminAdapter_DeactivateUser_ServerError(t *testing.T) {
	const identityID = "e1b2c3d4-e5f6-7890-abcd-ef1234567890"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
	err := adapter.DeactivateUser(context.Background(), identityID)

	if !errors.Is(err, ports.ErrAdminUnavailable) {
		t.Errorf("DeactivateUser() on 500 error = %v, want ErrAdminUnavailable", err)
	}
}

func TestAdminAdapter_DeactivateUser_NetworkError(t *testing.T) {
	const identityID = "f1b2c3d4-e5f6-7890-abcd-ef1234567890"

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() //nolint:errcheck

	adapter := kratos.NewAdminAdapter("http://"+addr, 0, newTestLogger())
	err = adapter.DeactivateUser(context.Background(), identityID)

	if !errors.Is(err, ports.ErrAdminUnavailable) {
		t.Errorf("DeactivateUser() network error = %v, want ErrAdminUnavailable", err)
	}
}

func TestAdminAdapter_ImplementsUserAdminInterface(t *testing.T) {
	// Compile-time assertion: AdminAdapter must satisfy ports.UserAdmin.
	var _ ports.UserAdmin = (*kratos.AdminAdapter)(nil)
}

// TestAdminAdapter_ListUsers_Total is issue #1537, item 4:
// GET /_vibewarden/admin/users reported "total": -1 for an empty list, where
// the answer is plainly 0. Kratos returns no total count, but a non-empty
// short page is the last page, which makes the count exact. A full page, and
// an empty page past the first (which may be a request beyond the end), leave
// the total unknown (-1), as documented on ports.PaginatedUsers.Total.
func TestAdminAdapter_ListUsers_Total(t *testing.T) {
	tests := []struct {
		name      string
		page      int
		perPage   int
		identityN int
		wantTotal int
	}{
		{"empty list is zero, not -1", 1, 20, 0, 0},
		{"short first page is exact", 1, 20, 3, 3},
		{"short later page counts full pages before it", 3, 20, 5, 45},
		{"full page leaves the total unknown", 1, 20, 20, -1},
		{"empty later page is unknown, not an offset", 2, 10, 0, -1},
		{"page far past the end does not fabricate a total", 50, 20, 0, -1},
		{"default per_page with empty list", 0, 0, 0, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixtures := make([]map[string]any, 0, tt.identityN)
			for i := 0; i < tt.identityN; i++ {
				fixtures = append(fixtures, identityFixture(
					"id-"+strconv.Itoa(i),
					"user"+strconv.Itoa(i)+"@example.com",
					"active",
				))
			}

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(fixtures)
			}))
			defer srv.Close()

			adapter := kratos.NewAdminAdapter(srv.URL, 0, newTestLogger())
			result, err := adapter.ListUsers(context.Background(), ports.Pagination{Page: tt.page, PerPage: tt.perPage})
			if err != nil {
				t.Fatalf("ListUsers() error = %v", err)
			}
			if result.Total != tt.wantTotal {
				t.Errorf("Total = %d, want %d (page=%d per_page=%d, %d identities returned)",
					result.Total, tt.wantTotal, tt.page, tt.perPage, tt.identityN)
			}
		})
	}
}
