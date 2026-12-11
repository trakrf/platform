package serve

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/notification/unsubscribe"
	"github.com/trakrf/platform/backend/internal/storage"
)

// noAlertEmails finds no email for any link.
type noAlertEmails struct{}

func (noAlertEmails) GetAlertEmail(context.Context, int, int64) (*storage.AlertEmail, error) {
	return nil, nil
}
func (noAlertEmails) GetEmailUnsubscribe(context.Context, int, string, int) (storage.EmailUnsubscribe, error) {
	return storage.EmailUnsubscribe{}, nil
}
func (noAlertEmails) SetEmailUnsubscribed(context.Context, int, string, *int, bool) error { return nil }

func TestRouter_UnsubscribeNeedsNoLogin(t *testing.T) {
	links, err := unsubscribe.NewLinks("https://app.example.com", strings.Repeat("s", 32))
	require.NoError(t, err)
	router := setupTestRouter(t, newUnsubscribeRoutes(links, noAlertEmails{}))
	token := links.Token(1, 42)
	do := func(method, target, contentType, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}

	w := do(http.MethodGet, unsubscribe.OneClickPath+"?token="+token, "", "")
	require.Equal(t, http.StatusSeeOther, w.Code)
	require.Equal(t, links.PageURL(token), w.Header().Get("Location"))

	// Reached the handler, not a login check: the email is simply not found.
	require.Equal(t, http.StatusNotFound, do(http.MethodPost, "/api/v1/notifications/unsubscribe/state", "application/json", `{"token":"`+token+`"}`).Code)
	require.Equal(t, http.StatusNotFound,
		do(http.MethodPost, unsubscribe.OneClickPath+"?token="+token, "application/x-www-form-urlencoded", "List-Unsubscribe=One-Click").Code)
	require.Equal(t, http.StatusUnsupportedMediaType,
		do(http.MethodPost, "/api/v1/notifications/unsubscribe", "text/plain", `{"token":"`+token+`"}`).Code)
}

func TestRouter_NoUnsubscribeRoutesWithoutAlertEmail(t *testing.T) {
	router := setupTestRouter(t, newUnsubscribeRoutes(nil, noAlertEmails{}))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, unsubscribe.OneClickPath+"?token=x", nil))
	require.NotEqual(t, http.StatusSeeOther, w.Code)
}
