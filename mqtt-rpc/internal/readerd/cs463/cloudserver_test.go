package cs463

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// cloudServerForm follows the markup a CS463 serves for /CloudServerDetail:
// single-quoted and unquoted attributes, a space after one "value=", a file
// input, and checkboxes both on and off.
const cloudServerForm = `<html><body>
<form action='CloudServerDetail' onsubmit='return validateInput()' method='post'>
<input type='text' name='serverid' value='TrakRF mqtt-rpc MQTT Server' readonly>
<input type='text' name='description' value='bench &amp; test'>
<select id='type' name='type'>
<option value='HTTP'>HTTP</option>
<option value='MQTT' selected>MQTT</option>
</select>
<select name='region'>
<option value='af-south-1'>af-south-1</option>
<option value='ap-east-1'>ap-east-1</option>
</select>
<input type='text' name='path' value='broker.example'>
<input type='number' id='port' name='port' value='8883' min=0>
<input type='text' name='clientid' value='csl-000001'>
<input type='text' name='username' value='old-user'>
<input type='text' name='password' value='old-secret'>
<input type='checkbox' id='enablessl' name='enablessl' value='enable' checked>
<select name='sslversion'>
<option value='TLSv1.2' selected>TLSv1.2</option>
<option value='TLSv1.1'>TLSv1.1</option>
</select>
<input type='text' id='filename' name='servercertfile' readonly value='trust-anchors.pem'>
<input type='file' id='file' name='file' value='trust-anchors.pem'>
<input type='checkbox' name='twowayauthentication' value='enable'>
<input type='text' name='topic' value= 'acme/dock-1/reads'>
<input type='checkbox' name='cleansession' value='enable' checked>
<select name='qos'>
<option value=0 selected>At most once</option>
<option value=1>At least once</option>
</select>
<input type='submit' value='Modify'>
</form></body></html>`

// fakeCloudServerPage serves the form and records what is posted back.
type fakeCloudServerPage struct {
	srv       *httptest.Server
	form      string
	reply     string
	posted    url.Values
	calls     []string
	loggedOut bool
}

func newFakeCloudServerPage(form, reply string) *fakeCloudServerPage {
	f := &fakeCloudServerPage{form: form, reply: reply}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/Logout":
			f.loggedOut = true
		case r.URL.Path == "/CloudServerDetail" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(f.form))
		case r.URL.Path == "/CloudServerDetail":
			_ = r.ParseForm()
			f.posted = r.PostForm
			_, _ = w.Write([]byte(f.reply))
		}
	}))
	return f
}

func TestSetCloudServerLogin_ChangesOnlyTheLogin(t *testing.T) {
	f := newFakeCloudServerPage(cloudServerForm, "Cloud Server Successful!")
	defer f.srv.Close()

	err := New(f.srv.URL, "trakrf", "pw", 0).SetCloudServerLogin(context.Background(), "TrakRF mqtt-rpc MQTT Server", "new-user", "new-secret")
	if err != nil {
		t.Fatalf("SetCloudServerLogin: %v", err)
	}
	want := url.Values{
		"serverid":       {"TrakRF mqtt-rpc MQTT Server"},
		"description":    {"bench & test"},
		"type":           {"MQTT"},
		"region":         {"af-south-1"}, // nothing marked: a browser sends the first
		"path":           {"broker.example"},
		"port":           {"8883"},
		"clientid":       {"csl-000001"},
		"username":       {"new-user"},
		"password":       {"new-secret"},
		"enablessl":      {"enable"},
		"sslversion":     {"TLSv1.2"},
		"servercertfile": {"trust-anchors.pem"},
		"topic":          {"acme/dock-1/reads"},
		"cleansession":   {"enable"},
		"qos":            {"0"},
	}
	if got := f.posted.Encode(); got != want.Encode() {
		t.Errorf("posted form\n got %s\nwant %s", got, want.Encode())
	}
	if wantCalls := "POST /Login,GET /CloudServerDetail,POST /CloudServerDetail,GET /Logout"; strings.Join(f.calls, ",") != wantCalls {
		t.Errorf("calls = %v, want %s", f.calls, wantCalls)
	}
}

func TestSetCloudServerLogin_ErrorsNeverCarryThePage(t *testing.T) {
	cases := map[string]*fakeCloudServerPage{
		"no form (the login page came back)": newFakeCloudServerPage("<html>old-secret<form><input name='username'></form></html>", ""),
		"write not confirmed":                newFakeCloudServerPage(cloudServerForm, "<html>failed: old-secret new-secret</html>"),
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			defer f.srv.Close()
			err := New(f.srv.URL, "trakrf", "pw", 0).SetCloudServerLogin(context.Background(), "TrakRF mqtt-rpc MQTT Server", "new-user", "new-secret")
			if err == nil {
				t.Fatal("want an error")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("error carries a password: %v", err)
			}
			if !f.loggedOut {
				t.Error("the web session was left held")
			}
		})
	}
}

func TestSetCloudServerLogin_LogsOutAfterTheCallersDeadline(t *testing.T) {
	f := newFakeCloudServerPage(cloudServerForm, "Cloud Server Successful!")
	defer f.srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	f.srv.Config.Handler = cancelAfterPost(f.srv.Config.Handler, cancel)

	// The reply is held, so some error always comes: it must be the cancel.
	if err := New(f.srv.URL, "trakrf", "pw", 0).SetCloudServerLogin(ctx, "TrakRF mqtt-rpc MQTT Server", "new-user", "new-secret"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the caller's context ending mid-write", err)
	}
	if !f.loggedOut {
		t.Error("the web session was left held")
	}
}

// cancelAfterPost ends the caller's context once the form has been posted, and
// holds the reply until the caller has given up: the reply must not beat the
// cancel.
func cancelAfterPost(next http.Handler, cancel context.CancelFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.URL.Path == "/CloudServerDetail" && r.Method == http.MethodPost {
			cancel()
			<-r.Context().Done()
		}
	})
}
