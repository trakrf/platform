package notificationrecipients

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/middleware"
	"github.com/trakrf/platform/backend/internal/models"
	"github.com/trakrf/platform/backend/internal/notification/inbox"
	"github.com/trakrf/platform/backend/internal/storage"
	"github.com/trakrf/platform/backend/internal/util/jwt"
)

const (
	inboxStreamPath = "/api/v1/notification-inbox/stream"
	streamTimeout   = 5 * time.Second
	streamOrgID     = 1
	streamUserID    = 10
)

// sessionClaims is a caller signed in to org 1 whose token expires at exp.
func sessionClaims(exp time.Time) *jwt.Claims {
	org := streamOrgID
	return &jwt.Claims{
		UserID:           streamUserID,
		CurrentOrgID:     &org,
		RegisteredClaims: gojwt.RegisteredClaims{ExpiresAt: &gojwt.NumericDate{Time: exp}},
	}
}

// fakeMembers answers every membership check with role and err, and every
// superadmin check with superadmin and superErr.
type fakeMembers struct {
	role       models.OrgRole
	err        error
	superadmin bool
	superErr   error
}

func (f fakeMembers) GetUserOrgRole(context.Context, int, int) (models.OrgRole, error) {
	return f.role, f.err
}

func (f fakeMembers) IsUserSuperadmin(context.Context, int) (bool, error) {
	return f.superadmin, f.superErr
}

var aMember = fakeMembers{role: models.RoleViewer}

// streamHandler is a handler with the inbox stream over b, or without the
// stream when b is nil.
func streamHandler(b *inbox.Broker, members orgMembers) *Handler {
	h := NewHandler(nil, "")
	if b != nil {
		h.WithInboxStream(b, members)
	}
	return h
}

// newInboxStreamServer mounts h's routes behind a stand-in for session auth
// that attaches claims (none when nil). The returned channel receives once
// each time a request's handler returns.
func newInboxStreamServer(t *testing.T, h *Handler, claims *jwt.Claims) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	returned := make(chan struct{}, 8)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			defer func() {
				select {
				case returned <- struct{}{}:
				default:
				}
			}()
			if claims != nil {
				req = req.WithContext(middleware.WithUserClaimsForTest(req.Context(), claims))
			}
			next.ServeHTTP(w, req)
		})
	})
	h.RegisterRoutes(r, func(next http.Handler) http.Handler { return next })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, returned
}

// newMemberStreamServer is the common case: a member's stream over b.
func newMemberStreamServer(t *testing.T, b *inbox.Broker, claims *jwt.Claims) *httptest.Server {
	t.Helper()
	srv, _ := newInboxStreamServer(t, streamHandler(b, aMember), claims)
	return srv
}

func getStream(t *testing.T, srv *httptest.Server) *http.Response {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + inboxStreamPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// withTimeout runs fn, closing body (which unblocks any read) if it takes
// longer than streamTimeout.
func withTimeout(t *testing.T, body io.Closer, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(streamTimeout):
		_ = body.Close()
		<-done
		t.Fatal("timed out reading the stream")
	}
}

// readFrame reads one SSE frame: the lines up to the next blank line.
func readFrame(t *testing.T, resp *http.Response, br *bufio.Reader) []string {
	t.Helper()
	var lines []string
	var err error
	withTimeout(t, resp.Body, func() {
		for {
			var line string
			line, err = br.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSuffix(line, "\n")
			if line == "" {
				return
			}
			lines = append(lines, line)
		}
	})
	require.NoError(t, err)
	return lines
}

// expectEnd asserts the server ends the response body.
func expectEnd(t *testing.T, resp *http.Response, br *bufio.Reader) (events int) {
	t.Helper()
	var err error
	withTimeout(t, resp.Body, func() {
		for {
			var line string
			line, err = br.ReadString('\n')
			if strings.HasPrefix(line, "event: ") {
				events++
			}
			if err != nil {
				return
			}
		}
	})
	assert.ErrorIs(t, err, io.EOF, "want the server to end the stream")
	return events
}

func connect(t *testing.T, srv *httptest.Server) (*http.Response, *bufio.Reader) {
	t.Helper()
	resp := getStream(t, srv)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	assert.Equal(t, "no-cache, no-transform", resp.Header.Get("Cache-Control"))
	assert.Equal(t, "no", resp.Header.Get("X-Accel-Buffering"))
	br := bufio.NewReader(resp.Body)
	require.Equal(t, []string{": connected"}, readFrame(t, resp, br))
	return resp, br
}

func TestInboxStream_DeliversTheCallersEvents(t *testing.T) {
	b := inbox.NewBroker()
	srv := newMemberStreamServer(t, b, sessionClaims(time.Now().Add(time.Hour)))
	resp, br := connect(t, srv)

	b.Publish(streamOrgID, streamUserID, inbox.Event{Type: inbox.EventCreated, Data: []byte(`{"id":42}`)})

	assert.Equal(t, []string{"event: notification.created", `data: {"id":42}`}, readFrame(t, resp, br))
}

func TestInboxStream_OtherMembersEventsNeverArrive(t *testing.T) {
	b := inbox.NewBroker()
	srv := newMemberStreamServer(t, b, sessionClaims(time.Now().Add(time.Hour)))
	resp, br := connect(t, srv)

	b.Publish(streamOrgID, streamUserID+1, inbox.Event{Type: inbox.EventCreated, Data: []byte(`{"for":"someone else"}`)})
	b.Publish(streamOrgID+1, streamUserID, inbox.Event{Type: inbox.EventCreated, Data: []byte(`{"for":"another org"}`)})
	b.Publish(streamOrgID, streamUserID, inbox.Event{Type: inbox.EventViewed, Data: []byte(`{"for":"me"}`)})

	assert.Equal(t, []string{"event: notification.viewed", `data: {"for":"me"}`}, readFrame(t, resp, br))
}

func TestInboxStream_FallingBehindEndsTheStream(t *testing.T) {
	b := inbox.NewBroker()
	srv := newMemberStreamServer(t, b, sessionClaims(time.Now().Add(time.Hour)))
	resp, br := connect(t, srv)

	// Large frames fill the socket while the client is not reading, so the
	// handler stalls on a write and the broker's buffer overflows.
	const published = 64
	big := bytes.Repeat([]byte("x"), 1<<20)
	for i := 0; i < published; i++ {
		b.Publish(streamOrgID, streamUserID, inbox.Event{Type: inbox.EventCreated, Data: big})
	}

	got := expectEnd(t, resp, br)
	assert.Less(t, got, published, "the stream ends early instead of delivering every event")
}

func TestInboxStream_EndsWhenTheTokenExpires(t *testing.T) {
	b := inbox.NewBroker()
	srv := newMemberStreamServer(t, b, sessionClaims(time.Now().Add(100*time.Millisecond)))
	resp := getStream(t, srv)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Zero(t, expectEnd(t, resp, bufio.NewReader(resp.Body)))
}

func TestInboxStream_RejectsACallerWithoutASession(t *testing.T) {
	srv := newMemberStreamServer(t, inbox.NewBroker(), nil)
	assert.Equal(t, http.StatusUnauthorized, getStream(t, srv).StatusCode)
}

func TestInboxStream_RequiresACurrentOrg(t *testing.T) {
	claims := sessionClaims(time.Now().Add(time.Hour))
	claims.CurrentOrgID = nil
	srv := newMemberStreamServer(t, inbox.NewBroker(), claims)
	assert.Equal(t, http.StatusUnprocessableEntity, getStream(t, srv).StatusCode)
}

func TestInboxStream_RouteAbsentWithoutABroker(t *testing.T) {
	srv, _ := newInboxStreamServer(t, streamHandler(nil, nil), sessionClaims(time.Now().Add(time.Hour)))
	assert.Equal(t, http.StatusNotFound, getStream(t, srv).StatusCode)
}

func TestInboxStream_RefusesANonMember(t *testing.T) {
	cases := map[string]fakeMembers{
		"not found":  {err: storage.ErrOrgUserNotFound},
		"empty role": {},
	}
	for name, members := range cases {
		t.Run(name, func(t *testing.T) {
			b := inbox.NewBroker()
			srv, _ := newInboxStreamServer(t, streamHandler(b, members), sessionClaims(time.Now().Add(time.Hour)))
			assert.Equal(t, http.StatusForbidden, getStream(t, srv).StatusCode)
		})
	}
}

func TestInboxStream_SuperadminNonMemberStreams(t *testing.T) {
	b := inbox.NewBroker()
	members := fakeMembers{err: storage.ErrOrgUserNotFound, superadmin: true}
	srv, _ := newInboxStreamServer(t, streamHandler(b, members), sessionClaims(time.Now().Add(time.Hour)))
	resp, br := connect(t, srv)

	b.Publish(streamOrgID, streamUserID, inbox.Event{Type: inbox.EventCreated, Data: []byte(`{"id":1}`)})

	assert.Equal(t, []string{"event: notification.created", `data: {"id":1}`}, readFrame(t, resp, br))
}

func TestInboxStream_MembershipCheckFailureIs500(t *testing.T) {
	cases := map[string]fakeMembers{
		"membership lookup": {err: errors.New("connection refused")},
		"superadmin lookup": {err: storage.ErrOrgUserNotFound, superErr: errors.New("connection refused")},
	}
	for name, members := range cases {
		t.Run(name, func(t *testing.T) {
			srv, _ := newInboxStreamServer(t, streamHandler(inbox.NewBroker(), members), sessionClaims(time.Now().Add(time.Hour)))
			assert.Equal(t, http.StatusInternalServerError, getStream(t, srv).StatusCode)
		})
	}
}

func TestInboxStream_StalledClientEndsAtTheWriteTimeout(t *testing.T) {
	b := inbox.NewBroker()
	h := streamHandler(b, aMember)
	h.writeTimeout = 100 * time.Millisecond
	srv, returned := newInboxStreamServer(t, h, sessionClaims(time.Now().Add(time.Hour)))
	connect(t, srv)

	// Fewer events than the broker buffers, so overflow cannot end the
	// stream; each far larger than the socket buffers, so with the client
	// not reading the handler's write stalls until its deadline.
	big := bytes.Repeat([]byte("x"), 4<<20)
	for i := 0; i < 8; i++ {
		b.Publish(streamOrgID, streamUserID, inbox.Event{Type: inbox.EventCreated, Data: big})
	}

	select {
	case <-returned:
	case <-time.After(streamTimeout):
		t.Fatal("a stalled stream outlived its write timeout")
	}
}

func TestInboxStream_BrokerCloseEndsTheStream(t *testing.T) {
	b := inbox.NewBroker()
	srv := newMemberStreamServer(t, b, sessionClaims(time.Now().Add(time.Hour)))
	resp, br := connect(t, srv)

	b.Close()

	assert.Zero(t, expectEnd(t, resp, br))
}

func TestInboxStream_ClosedBrokerRefusesNewStreams(t *testing.T) {
	b := inbox.NewBroker()
	b.Close()
	srv := newMemberStreamServer(t, b, sessionClaims(time.Now().Add(time.Hour)))
	assert.Equal(t, http.StatusServiceUnavailable, getStream(t, srv).StatusCode)
}

func TestInboxStream_EvictedStreamIsToldWhy(t *testing.T) {
	b := inbox.NewBroker()
	srv := newMemberStreamServer(t, b, sessionClaims(time.Now().Add(time.Hour)))
	first, firstBr := connect(t, srv)

	// The broker keeps 16 streams per member; the 17th evicts the first.
	for i := 0; i < 16; i++ {
		connect(t, srv)
	}

	assert.Equal(t, []string{"event: " + inbox.EventEvicted, "data: {}"}, readFrame(t, first, firstBr))
	assert.Zero(t, expectEnd(t, first, firstBr), "the stream ends after stream.evicted")
}
