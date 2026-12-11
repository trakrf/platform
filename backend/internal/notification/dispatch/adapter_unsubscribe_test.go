package dispatch_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/rs/zerolog"
	"github.com/trakrf/platform/backend/internal/notification/dispatch"
	"github.com/trakrf/platform/backend/internal/notification/email"
	"github.com/trakrf/platform/backend/internal/notification/sms"
)

// fakeLinks makes deterministic, readable links so tests can assert on them.
type fakeLinks struct {
	gotOrg      int
	gotPublicID int64
}

func (f *fakeLinks) Token(orgID int, publicID int64) string {
	f.gotOrg, f.gotPublicID = orgID, publicID
	return fmt.Sprintf("tok-%d-%d", orgID, publicID)
}
func (f *fakeLinks) PageURL(token string) string { return "https://app.test/unsubscribe?t=" + token }
func (f *fakeLinks) OneClickURL(token string) string {
	return "https://app.test/api/v1/unsubscribe/one-click?t=" + token
}

const (
	wantFooter   = "\n\n--\nUnsubscribe or change which alerts you get:\nhttps://app.test/unsubscribe?t=tok-7-555"
	wantOneClick = "<https://app.test/api/v1/unsubscribe/one-click?t=tok-7-555>"
)

func TestAdapter_EmailCarriesUnsubscribeLinkAndHeaders(t *testing.T) {
	fe := &fakeEmail{sub: email.Submission{ProviderMessageID: "re_1"}}
	links := &fakeLinks{}
	a, err := dispatch.New(dispatch.Deps{Email: fe, Suppressions: &fakeChecker{}, Unsubscribe: links, Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Send(context.Background(), emailCmd(t, "s")); err != nil {
		t.Fatal(err)
	}
	if links.gotOrg != 7 || links.gotPublicID != 555 {
		t.Fatalf("token made for org %d delivery %d, want org 7 public id 555", links.gotOrg, links.gotPublicID)
	}
	want := email.Command{
		DeliveryID: "d-1", To: addrEmail, Subject: "s",
		Text: "line1\nline2" + wantFooter,
		Headers: map[string]string{
			"List-Unsubscribe":      wantOneClick,
			"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		},
	}
	if len(fe.calls) != 1 || !reflect.DeepEqual(fe.calls[0], want) {
		t.Fatalf("calls = %+v, want %+v", fe.calls, want)
	}
}

func TestAdapter_EmailRetrySendsIdenticalCommand(t *testing.T) {
	fe := &fakeEmail{err: &email.ProviderError{Kind: email.ErrorTimeout, OutcomeUnknown: true}}
	a, _ := newAdapter(t, fe, nil, &fakeChecker{})
	cmd := emailCmd(t, "s")
	for i := 0; i < 2; i++ {
		if _, err := a.Send(context.Background(), cmd); err == nil {
			t.Fatal("expected a retryable error")
		}
	}
	if len(fe.calls) != 2 || !reflect.DeepEqual(fe.calls[0], fe.calls[1]) {
		t.Fatalf("a retry must send the same content under the same key: %+v", fe.calls)
	}
}

func TestAdapter_SMSHasNoUnsubscribeLink(t *testing.T) {
	fs := &fakeSMS{}
	links := &fakeLinks{}
	a, err := dispatch.New(dispatch.Deps{SMS: fs, Email: &fakeEmail{}, Suppressions: &fakeChecker{}, Unsubscribe: links, Log: zerolog.Nop()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Send(context.Background(), smsCmd(t)); err != nil {
		t.Fatal(err)
	}
	want := sms.Command{DeliveryID: "d-1", ToE164: addrPhone, Body: "line1\nline2"}
	if len(fs.calls) != 1 || fs.calls[0] != want {
		t.Fatalf("calls = %+v, want %+v", fs.calls, want)
	}
	if links.gotPublicID != 0 {
		t.Fatal("an SMS must not make an unsubscribe token")
	}
}

func TestAdapter_EmailWithoutPublicIDFailsPermanently(t *testing.T) {
	fe := &fakeEmail{}
	a, buf := newAdapter(t, fe, nil, &fakeChecker{})
	cmd := emailCmd(t, "s")
	cmd.PublicID = 0
	_, err := a.Send(context.Background(), cmd)
	assertPermanent(t, err, "missing_public_id")
	if len(fe.calls) != 0 {
		t.Fatal("an email without a working unsubscribe link must not be sent")
	}
	if buf.Len() == 0 {
		t.Fatal("expected the permanent failure to be logged")
	}
}

func TestNew_EmailRequiresUnsubscribeLinks(t *testing.T) {
	if _, err := dispatch.New(dispatch.Deps{Email: &fakeEmail{}, Suppressions: &fakeChecker{}}); err == nil {
		t.Fatal("expected error: email without unsubscribe links")
	}
	if _, err := dispatch.New(dispatch.Deps{SMS: &fakeSMS{}, Suppressions: &fakeChecker{}}); err != nil {
		t.Fatalf("SMS alone needs no unsubscribe links: %v", err)
	}
}
