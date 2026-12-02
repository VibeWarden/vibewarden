package kratos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/vibewarden/vibewarden/internal/domain/user"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// kratosAdminIdentity mirrors the identity object returned by the Kratos admin API.
type kratosAdminIdentity struct {
	ID        string         `json:"id"`
	State     string         `json:"state"`
	Traits    map[string]any `json:"traits"`
	CreatedAt string         `json:"created_at"`
}

// kratosCreateIdentityRequest is the body sent to POST /admin/identities.
type kratosCreateIdentityRequest struct {
	SchemaID string         `json:"schema_id"`
	Traits   map[string]any `json:"traits"`
}

// kratosPatchOp is a single JSON Patch operation as defined in RFC 6902.
// Kratos v25+ requires JSON Patch format for PATCH /admin/identities/:id.
type kratosPatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value string `json:"value"`
}

// kratosRecoveryCodeRequest is the body sent to POST /admin/recovery/code.
// This endpoint replaced POST /admin/recovery/link in Kratos v25.
type kratosRecoveryCodeRequest struct {
	IdentityID string `json:"identity_id"`
}

// kratosRecoveryCodeResponse mirrors the response from POST /admin/recovery/code.
type kratosRecoveryCodeResponse struct {
	RecoveryLink string `json:"recovery_link"`
	RecoveryCode string `json:"recovery_code"`
}

// AdminAdapter implements ports.UserAdmin using the Ory Kratos admin API.
// It communicates over plain net/http, matching the pattern of the existing
// Adapter for the public API — no kratos-client-go is used.
type AdminAdapter struct {
	adminURL string
	client   *http.Client
	logger   *slog.Logger
}

// NewAdminAdapter creates a new AdminAdapter.
// adminURL is the base URL of the Kratos admin API (e.g. "http://localhost:4434").
// Pass zero for timeout to use the default of 5 seconds.
func NewAdminAdapter(adminURL string, timeout time.Duration, logger *slog.Logger) *AdminAdapter {
	if timeout == 0 {
		timeout = defaultTimeout
	}
	return &AdminAdapter{
		adminURL: adminURL,
		client:   &http.Client{Timeout: timeout},
		logger:   logger,
	}
}

// ListUsers implements ports.UserAdmin.
// It calls GET /admin/identities with per_page and page query parameters.
// Kratos v25+ uses 0-indexed pages; ports.Pagination.Page is 1-indexed, so
// the adapter subtracts 1 before sending.
func (a *AdminAdapter) ListUsers(ctx context.Context, pagination ports.Pagination) (*ports.PaginatedUsers, error) {
	page := pagination.Page
	if page < 1 {
		page = 1
	}
	// Convert to 0-indexed page offset required by Kratos v25+.
	kratosPage := page - 1

	perPage := pagination.PerPage
	if perPage < 1 {
		perPage = 25
	}

	endpoint := fmt.Sprintf("%s/admin/identities?page=%d&per_page=%d", a.adminURL, kratosPage, perPage)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("building list identities request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, a.wrapNetworkError(ctx, "list identities", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // response body close error is not actionable

	if err := a.checkAdminError(ctx, resp, "list identities"); err != nil {
		return nil, err
	}

	var identities []kratosAdminIdentity
	if err := json.NewDecoder(resp.Body).Decode(&identities); err != nil {
		return nil, fmt.Errorf("decoding list identities response: %w: %w", err, ports.ErrAdminUnavailable)
	}

	users := make([]user.User, 0, len(identities))
	for _, id := range identities {
		users = append(users, mapIdentityToUser(id))
	}

	return &ports.PaginatedUsers{
		Users: users,
		Total: deriveTotal(page, perPage, len(identities)),
	}, nil
}

// deriveTotal computes the total identity count from a single page of results.
//
// Kratos' list endpoint returns no total count, so the adapter used to report
// -1 unconditionally — including for an empty list, where the answer is
// plainly 0 (#1537). The total can be derived exactly in two cases:
//
//   - A non-empty short page (fewer items than per_page) is the last page, so
//     every preceding page was full: (page-1)*per_page + len(page).
//   - An empty first page means there are no identities at all: 0.
//
// An empty page past the first proves nothing, because the caller may simply
// have asked for a page beyond the end — `page=50&per_page=20` on a three-user
// install would otherwise fabricate a total of 980. A full page is likewise
// unknown, since there may be more identities beyond it. Both report -1, as
// documented on ports.PaginatedUsers.Total.
//
// page is 1-indexed.
func deriveTotal(page, perPage, got int) int {
	switch {
	case got >= perPage:
		return -1 // a full page: there may be more identities beyond it.
	case got == 0 && page > 1:
		return -1 // may be a page past the end: the offset is not a count.
	default:
		return (page-1)*perPage + got
	}
}

// GetUser implements ports.UserAdmin.
// It calls GET /admin/identities/:id.
func (a *AdminAdapter) GetUser(ctx context.Context, id string) (*user.User, error) {
	endpoint := fmt.Sprintf("%s/admin/identities/%s", a.adminURL, url.PathEscape(id))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("building get identity request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, a.wrapNetworkError(ctx, "get identity", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // response body close error is not actionable

	if resp.StatusCode == http.StatusNotFound {
		return nil, ports.ErrUserNotFound
	}

	if err := a.checkAdminError(ctx, resp, "get identity"); err != nil {
		return nil, err
	}

	var identity kratosAdminIdentity
	if err := json.NewDecoder(resp.Body).Decode(&identity); err != nil {
		return nil, fmt.Errorf("decoding get identity response: %w: %w", err, ports.ErrAdminUnavailable)
	}

	u := mapIdentityToUser(identity)
	return &u, nil
}

// InviteUser implements ports.UserAdmin.
// It calls POST /admin/identities to create the identity, then
// POST /admin/recovery/code to obtain a one-time recovery link.
// The /admin/recovery/link endpoint was removed in Kratos v25.
func (a *AdminAdapter) InviteUser(ctx context.Context, email string) (*ports.InviteResult, error) {
	// Step 1: Create the identity.
	createBody := kratosCreateIdentityRequest{
		SchemaID: "default",
		Traits:   map[string]any{"email": email},
	}
	bodyBytes, err := json.Marshal(createBody)
	if err != nil {
		return nil, fmt.Errorf("marshalling create identity request: %w", err)
	}

	createEndpoint := fmt.Sprintf("%s/admin/identities", a.adminURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, createEndpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("building create identity request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, a.wrapNetworkError(ctx, "create identity", createEndpoint, err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // response body close error is not actionable

	if resp.StatusCode == http.StatusConflict {
		return nil, ports.ErrUserAlreadyExists
	}

	if err := a.checkAdminError(ctx, resp, "create identity"); err != nil {
		return nil, err
	}

	var created kratosAdminIdentity
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return nil, fmt.Errorf("decoding create identity response: %w: %w", err, ports.ErrAdminUnavailable)
	}

	// Step 2: Generate a one-time recovery link.
	recoveryLink, err := a.generateRecoveryLink(ctx, created.ID)
	if err != nil {
		// Recovery link failure is non-fatal — we return the user but log the error.
		// The admin can re-trigger a recovery link separately.
		a.logger.WarnContext(ctx, "failed to generate recovery link after user creation",
			slog.String("identity_id", created.ID),
			slog.String("error", err.Error()),
		)
		recoveryLink = ""
	}

	u := mapIdentityToUser(created)
	return &ports.InviteResult{
		User:         u,
		RecoveryLink: recoveryLink,
	}, nil
}

// DeactivateUser implements ports.UserAdmin.
// It calls PATCH /admin/identities/:id with a JSON Patch payload (RFC 6902).
// Kratos v25+ requires Content-Type: application/json-patch+json and a JSON
// Patch array; the earlier plain-object body format returns 400.
func (a *AdminAdapter) DeactivateUser(ctx context.Context, id string) error {
	patchOps := []kratosPatchOp{
		{Op: "replace", Path: "/state", Value: "inactive"},
	}
	bodyBytes, err := json.Marshal(patchOps)
	if err != nil {
		return fmt.Errorf("marshalling patch identity request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/admin/identities/%s", a.adminURL, url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("building patch identity request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json-patch+json")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return a.wrapNetworkError(ctx, "deactivate identity", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // response body close error is not actionable

	if resp.StatusCode == http.StatusNotFound {
		return ports.ErrUserNotFound
	}

	if err := a.checkAdminError(ctx, resp, "deactivate identity"); err != nil {
		return err
	}

	return nil
}

// generateRecoveryLink calls POST /admin/recovery/code for the given identity
// ID and returns the one-time recovery link. The /admin/recovery/link endpoint
// was removed in Kratos v25; /admin/recovery/code is its replacement and
// returns the same recovery_link field alongside a recovery_code.
func (a *AdminAdapter) generateRecoveryLink(ctx context.Context, identityID string) (string, error) {
	body := kratosRecoveryCodeRequest{IdentityID: identityID}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("marshalling recovery code request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/admin/recovery/code", a.adminURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("building recovery code request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return "", a.wrapNetworkError(ctx, "recovery code", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // response body close error is not actionable

	if err := a.checkAdminError(ctx, resp, "recovery code"); err != nil {
		return "", err
	}

	var codeResp kratosRecoveryCodeResponse
	if err := json.NewDecoder(resp.Body).Decode(&codeResp); err != nil {
		return "", fmt.Errorf("decoding recovery code response: %w", err)
	}

	return codeResp.RecoveryLink, nil
}

// checkAdminError inspects resp.StatusCode and returns the appropriate sentinel
// error for non-success responses. It is a no-op for 2xx responses.
func (a *AdminAdapter) checkAdminError(ctx context.Context, resp *http.Response, operation string) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	if resp.StatusCode >= 500 {
		a.logger.ErrorContext(ctx, "kratos admin API server error",
			slog.String("operation", operation),
			slog.Int("status", resp.StatusCode),
		)
		return fmt.Errorf("kratos admin %s responded with %d: %w", operation, resp.StatusCode, ports.ErrAdminUnavailable)
	}

	// Unexpected 4xx (other than 404 and 409, which callers handle before calling here).
	return fmt.Errorf("kratos admin %s unexpected status %d: %w", operation, resp.StatusCode, ports.ErrAdminUnavailable)
}

// wrapNetworkError wraps a network-level error from the admin API into ErrAdminUnavailable.
func (a *AdminAdapter) wrapNetworkError(ctx context.Context, operation, endpoint string, err error) error {
	a.logger.ErrorContext(ctx, "kratos admin API request failed",
		slog.String("operation", operation),
		slog.String("url", endpoint),
		slog.String("error", err.Error()),
	)
	return fmt.Errorf("kratos admin %s unreachable: %w", operation, ports.ErrAdminUnavailable)
}

// mapIdentityToUser converts a kratosAdminIdentity to a domain user.User.
func mapIdentityToUser(id kratosAdminIdentity) user.User {
	status := user.StatusActive
	if id.State == "inactive" {
		status = user.StatusInactive
	}

	var email string
	if e, ok := id.Traits["email"].(string); ok {
		email = e
	}

	createdAt := time.Time{}
	if id.CreatedAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, id.CreatedAt); err == nil {
			createdAt = t
		}
	}

	return user.User{
		ID:        id.ID,
		Email:     email,
		Status:    status,
		CreatedAt: createdAt,
	}
}
