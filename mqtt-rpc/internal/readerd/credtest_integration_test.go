package readerd

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// These tests run against a real Mosquitto loaded with testdata/mosquitto, and
// are skipped unless MQTTRPC_IT_BROKER names it (mqtt://host:port, no login).
// CREDENTIALS.md says how to start one.

const itBase = "trakrf.id/it-reader"

func itBroker(t *testing.T) string {
	t.Helper()
	b := os.Getenv("MQTTRPC_IT_BROKER")
	if b == "" {
		t.Skip("MQTTRPC_IT_BROKER not set; see CREDENTIALS.md")
	}
	return b
}

func itLogin(user string) credential.Login {
	return credential.Login{Username: "it-" + user, Password: "it-pass-" + user}
}

func itURL(broker string, l credential.Login) string {
	u, _ := url.Parse(broker)
	u.User = url.UserPassword(l.Username, l.Password)
	return u.String()
}

func itTester(broker string) *BrokerTester {
	log := zerolog.Nop()
	return NewBrokerTester(BrokerConfig{URL: broker, BaseTopic: itBase, RPCClientID: "it-reader-rpc"}, &log)
}

func TestIntegration_BrokerTester_AcceptsAWorkingLogin(t *testing.T) {
	broker := itBroker(t)
	require.NoError(t, itTester(broker).TestCredential(t.Context(), itLogin("b")))
}

func TestIntegration_BrokerTester_RefusesAWrongPassword(t *testing.T) {
	broker := itBroker(t)
	l := credential.Login{Username: "it-b", Password: "not-the-password-5e1a"}
	err := itTester(broker).TestCredential(t.Context(), l)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), l.Password)
}

// The broker grants the subscription and drops what it may not deliver, so
// only a message that arrives proves the login can read its rpc topic.
func TestIntegration_BrokerTester_RefusesALoginThatCannotReadItsRPCTopic(t *testing.T) {
	broker := itBroker(t)
	err := itTester(broker).TestCredential(t.Context(), itLogin("c"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), readerrpc.RPCTopic(itBase))
	assert.NotContains(t, err.Error(), itLogin("c").Password)
}

// fileWriter saves the login where the next daemon reads it, as the reader's
// own config does.
type fileWriter struct {
	mu    sync.Mutex
	login credential.Login
}

func (f *fileWriter) CurrentCredential() (credential.Login, error) { return f.saved(), nil }

func (f *fileWriter) RestoreCredential(l credential.Login) error { return f.WriteCredential(l) }

func (f *fileWriter) WriteCredential(l credential.Login) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.login = l
	return nil
}

func (f *fileWriter) saved() credential.Login {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.login
}

type itReader struct {
	d        *Daemon
	restarts chan struct{}
}

// startReader runs a daemon on the login, with a key and store that survive
// its restarts, as /opt/trakrf/credential does.
func startReader(t *testing.T, broker string, l credential.Login, key *credential.Key, store credential.Store, w *fileWriter) *itReader {
	t.Helper()
	log := zerolog.New(zerolog.NewTestWriter(t))
	cfg := Config{Broker: BrokerConfig{URL: itURL(broker, l), BaseTopic: itBase, ReadsTopic: itBase + "/reads", RPCClientID: "it-reader-rpc"}}
	r := &itReader{restarts: make(chan struct{}, 1)}
	r.d = New(cfg, &fakeAdapter{}, &log)
	r.d.powerDelay = 50 * time.Millisecond
	r.d.SetCredentialKey(key)
	r.d.SetCredentialRotation(w, NewBrokerTester(cfg.Broker, &log), store, func() {
		select {
		case r.restarts <- struct{}{}:
		default:
		}
	})
	require.NoError(t, r.d.Start())
	t.Cleanup(r.d.Stop)
	return r
}

// call sends one request as the cloud would and returns the reply. Only a
// GetCapabilities is sent again while the daemon may still be subscribing: a
// second rotation request would be refused as already running.
func call(t *testing.T, broker, method string, params any) readerrpc.Response {
	t.Helper()
	nonce := make([]byte, 6)
	_, _ = rand.Read(nonce)
	reply := "trakrf-cli/" + hex.EncodeToString(nonce) + "/reply"
	cloud := itLogin("cloud")
	c := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(broker).SetClientID("it-cloud-" + hex.EncodeToString(nonce)).
		SetUsername(cloud.Username).SetPassword(cloud.Password))
	tok := c.Connect()
	require.True(t, tok.WaitTimeout(10*time.Second))
	require.NoError(t, tok.Error())
	defer c.Disconnect(0)
	got := make(chan []byte, 1)
	tok = c.Subscribe(reply, 1, func(_ mqtt.Client, m mqtt.Message) { got <- m.Payload() })
	require.True(t, tok.WaitTimeout(10*time.Second))
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	req, _ := json.Marshal(readerrpc.Request{ID: 7, Src: reply, Method: method, Params: raw})

	deadline := time.After(40 * time.Second)
	for sent := false; ; {
		if !sent || method == readerrpc.MethodGetCapabilities {
			c.Publish(readerrpc.RPCTopic(itBase), 1, false, req).WaitTimeout(5 * time.Second)
			sent = true
		}
		select {
		case b := <-got:
			var resp readerrpc.Response
			require.NoError(t, json.Unmarshal(b, &resp))
			return resp
		case <-time.After(2 * time.Second):
		case <-deadline:
			t.Fatalf("no reply to %s", method)
		}
	}
}

func rotateTo(t *testing.T, broker string, l credential.Login) readerrpc.Response {
	t.Helper()
	resp := call(t, broker, readerrpc.MethodGetCapabilities, nil)
	require.Nil(t, resp.Error)
	var caps readerrpc.Capabilities
	require.NoError(t, json.Unmarshal(resp.Result, &caps))
	require.NotNil(t, caps.Daemon)
	sealed, err := credential.Seal(caps.Daemon.CredentialPubkey, []byte(l.Password))
	require.NoError(t, err)
	return call(t, broker, readerrpc.MethodDaemonRotateCredential, readerrpc.RotateCredentialParams{Username: l.Username, SealedPassword: sealed, RequestID: "it"})
}

func waitRestart(t *testing.T, r *itReader) {
	t.Helper()
	select {
	case <-r.restarts:
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon did not restart onto the new login")
	}
	r.d.Stop()
}

// A to B is tested, saved and confirmed after the restart; then C, which
// cannot read its rpc topic, is refused and the reader stays on B.
func TestIntegration_RotateCredential_EndToEnd(t *testing.T) {
	broker := itBroker(t)
	dir := t.TempDir()
	key, err := credential.LoadOrCreate(dir + "/key")
	require.NoError(t, err)
	store := credential.Store{Dir: dir}
	w := &fileWriter{login: itLogin("a")}

	onA := startReader(t, broker, w.saved(), &key, store, w)
	resp := rotateTo(t, broker, itLogin("b"))
	require.Nil(t, resp.Error, "rotate to B: %+v", resp.Error)
	assert.Equal(t, itLogin("b"), w.saved())
	waitRestart(t, onA)

	onB := startReader(t, broker, w.saved(), &key, store, w)
	// The reader's own app, publishing on B as the daemon is: its heartbeat.
	b := itLogin("b")
	app := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(broker).SetClientID("it-reader-app").
		SetUsername(b.Username).SetPassword(b.Password))
	tok := app.Connect()
	require.True(t, tok.WaitTimeout(10*time.Second))
	require.NoError(t, tok.Error())
	defer app.Disconnect(0)
	require.Eventually(t, func() bool {
		app.Publish(itBase+"/reads", 0, false, `{"heartbeat":true}`)
		last, err := store.Last()
		return err == nil && last != nil && last.State == readerrpc.CredentialStateConfirmed
	}, 40*time.Second, 200*time.Millisecond, "the new login was never confirmed")
	p, err := store.Pending()
	require.NoError(t, err)
	assert.Nil(t, p)

	resp = rotateTo(t, broker, itLogin("c"))
	require.NotNil(t, resp.Error)
	assert.Equal(t, readerrpc.CodeCredentialRefused, resp.Error.Code)
	assert.True(t, strings.Contains(resp.Error.Message, "test connection failed"), resp.Error.Message)
	assert.Equal(t, itLogin("b"), w.saved())
	select {
	case <-onB.restarts:
		t.Fatal("a refused rotation restarted the daemon")
	case <-time.After(300 * time.Millisecond):
	}
}
