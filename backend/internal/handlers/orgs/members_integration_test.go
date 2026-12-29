//go:build integration

package orgs_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/trakrf/platform/backend/internal/models"
	orgsservice "github.com/trakrf/platform/backend/internal/services/orgs"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/testutil"
)

func postMember(t *testing.T, store *storage.Storage, token string, orgID int, payload string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/orgs/%d/members", orgID), bytes.NewBufferString(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newAdminOrgRouter(t, store).ServeHTTP(w, req)
	return w
}

func userIDByEmail(t *testing.T, store *storage.Storage, email string) int {
	t.Helper()
	usr, err := store.GetUserByEmail(context.Background(), email)
	require.NoError(t, err)
	require.NotNil(t, usr)
	return usr.ID
}

func TestAddMember_SuperadminAddsToForeignOrgAndCancelsInvite(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-add-member")
	t.Setenv("RESEND_API_KEY", "")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	super := seedSessionUser(t, store.Pool().(*pgxpool.Pool), "super@example.com", true)
	seedSessionUser(t, store.Pool().(*pgxpool.Pool), "new@example.com", false)
	superID := userIDByEmail(t, store, "super@example.com")
	newID := userIDByEmail(t, store, "new@example.com")

	org, err := store.CreateOrganization(ctx, "Target Org", "target-org")
	require.NoError(t, err)
	other, err := store.CreateOrganization(ctx, "Other Org", "other-org")
	require.NoError(t, err)

	expires := time.Now().Add(time.Hour)
	_, err = store.CreateInvitation(ctx, org.ID, "new@example.com", models.RoleViewer, "hash-target", superID, expires)
	require.NoError(t, err)
	_, err = store.CreateInvitation(ctx, org.ID, "someone-else@example.com", models.RoleViewer, "hash-else", superID, expires)
	require.NoError(t, err)
	_, err = store.CreateInvitation(ctx, other.ID, "new@example.com", models.RoleViewer, "hash-other", superID, expires)
	require.NoError(t, err)

	w := postMember(t, store, super, org.ID, `{"email":"New@Example.com","role":"manager"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	role, err := store.GetUserOrgRole(ctx, newID, org.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RoleManager, role)

	service := orgsservice.NewService(store.Pool().(*pgxpool.Pool), store, nil)
	require.NoError(t, service.SetCurrentOrg(ctx, newID, org.ID), "the new member can switch to the org")

	pending, err := store.HasPendingInvitation(ctx, org.ID, "new@example.com")
	require.NoError(t, err)
	assert.False(t, pending, "their invite to this org is cancelled")
	pending, err = store.HasPendingInvitation(ctx, org.ID, "someone-else@example.com")
	require.NoError(t, err)
	assert.True(t, pending, "another person's invite is untouched")
	pending, err = store.HasPendingInvitation(ctx, other.ID, "new@example.com")
	require.NoError(t, err)
	assert.True(t, pending, "their invite to another org is untouched")
}

func TestAddMember_RefusalsChangeNothing(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-add-member")
	t.Setenv("RESEND_API_KEY", "")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	ctx := context.Background()

	super := seedSessionUser(t, pool, "super@example.com", true)
	orgAdmin := seedSessionUser(t, pool, "admin@example.com", false)
	seedSessionUser(t, pool, "new@example.com", false)
	superID := userIDByEmail(t, store, "super@example.com")
	adminID := userIDByEmail(t, store, "admin@example.com")

	org, err := store.CreateOrganization(ctx, "Target Org", "target-org")
	require.NoError(t, err)
	require.NoError(t, store.AddUserToOrg(ctx, org.ID, adminID, models.RoleAdmin))
	deleted, err := store.CreateOrganization(ctx, "Deleted Org", "deleted-org")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE trakrf.organizations SET deleted_at = NOW() WHERE id = $1`, deleted.ID)
	require.NoError(t, err)

	// A live invite for someone who is already a member: the refused add must
	// roll its cancellation back.
	_, err = store.CreateInvitation(ctx, org.ID, "admin@example.com", models.RoleViewer, "hash-admin", superID, time.Now().Add(time.Hour))
	require.NoError(t, err)

	countMembers := func() (n int) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT COUNT(*) FROM trakrf.org_users`).Scan(&n))
		return n
	}
	before := countMembers()

	cases := []struct {
		name, token, payload string
		orgID, status        int
		detail               string
	}{
		{"unknown email", super, `{"email":"nobody@example.com","role":"viewer"}`, org.ID, http.StatusNotFound, "sign up"},
		{"existing member", super, `{"email":"admin@example.com","role":"viewer"}`, org.ID, http.StatusConflict, "already a member"},
		{"missing org", super, `{"email":"new@example.com","role":"viewer"}`, 999999999, http.StatusNotFound, "Organization not found"},
		{"deleted org", super, `{"email":"new@example.com","role":"viewer"}`, deleted.ID, http.StatusNotFound, "Organization not found"},
		{"owner role", super, `{"email":"new@example.com","role":"owner"}`, org.ID, http.StatusBadRequest, ""},
		{"bad email", super, `{"email":"nope","role":"viewer"}`, org.ID, http.StatusBadRequest, ""},
		{"org admin", orgAdmin, `{"email":"new@example.com","role":"viewer"}`, org.ID, http.StatusForbidden, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postMember(t, store, tc.token, tc.orgID, tc.payload)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.detail)
			assert.Equal(t, before, countMembers())
		})
	}

	role, err := store.GetUserOrgRole(ctx, adminID, org.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RoleAdmin, role, "a refused add does not change the existing role")
	pending, err := store.HasPendingInvitation(ctx, org.ID, "admin@example.com")
	require.NoError(t, err)
	assert.True(t, pending, "a refused add leaves the invite alone")
}

// Where an invitation can be mailed, it is the only way in.
func TestAddMember_RefusedWhereEmailIsSetUp(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-add-member")
	t.Setenv("RESEND_API_KEY", "re_test")
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	ctx := context.Background()

	super := seedSessionUser(t, pool, "super@example.com", true)
	seedSessionUser(t, pool, "new@example.com", false)
	org, err := store.CreateOrganization(ctx, "Target Org", "target-org")
	require.NoError(t, err)
	_, err = store.CreateInvitation(ctx, org.ID, "new@example.com", models.RoleViewer, "hash-target",
		userIDByEmail(t, store, "super@example.com"), time.Now().Add(time.Hour))
	require.NoError(t, err)

	w := postMember(t, store, super, org.ID, `{"email":"new@example.com","role":"manager"}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "Send an invitation instead")

	_, err = store.GetUserOrgRole(ctx, userIDByEmail(t, store, "new@example.com"), org.ID)
	assert.ErrorIs(t, err, storage.ErrOrgUserNotFound)
	pending, err := store.HasPendingInvitation(ctx, org.ID, "new@example.com")
	require.NoError(t, err)
	assert.True(t, pending, "their invite is untouched")
}
