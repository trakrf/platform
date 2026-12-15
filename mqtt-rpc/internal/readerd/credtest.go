package readerd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"

	"github.com/trakrf/platform/mqtt-rpc/internal/credential"
	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// BrokerTester proves a broker login on a connection of its own before a
// rotation saves it. The broker grants a subscription it will never deliver on
// and drops a publish it does not allow, both without an error, so the login
// passes only if its own messages come back to it:
//
//   - one on the rpc topic, which the daemon must read on that login. It is a
//     Reader.GetCapabilities with no reply topic, so the daemon answers nobody.
//   - one on <base>/credtest/<nonce>, which shows it may write and read in the
//     reader's subtree, where the daemon publishes its status and self-test.
//
// It never publishes to the reads or status topics.
type BrokerTester struct {
	broker   string // without a login
	caCert   string
	base     string
	clientID string
	log      *zerolog.Logger
}

// NewBrokerTester tests logins against the daemon's broker, base topic and
// trust bundle.
func NewBrokerTester(b BrokerConfig, log *zerolog.Logger) *BrokerTester {
	broker := b.URL
	if u, err := url.Parse(b.URL); err == nil {
		u.User = nil
		broker = u.String()
	}
	return &BrokerTester{broker: broker, caCert: b.CACertPath, base: b.BaseTopic, clientID: b.RPCClientID + "-credtest", log: log}
}

// TestCredential connects with l and checks it can read and write as the
// daemon must. Its errors never contain the password.
func (t *BrokerTester) TestCredential(ctx context.Context, l credential.Login) error {
	// A login that fails shows it only by silence: never wait unbounded.
	ctx, cancel := context.WithTimeout(ctx, rotateTestTimeout)
	defer cancel()
	opts := mqtt.NewClientOptions().
		AddBroker(t.broker).
		SetClientID(t.clientID).
		SetUsername(l.Username).
		SetPassword(l.Password).
		SetCleanSession(true).
		SetAutoReconnect(false).
		SetConnectRetry(false)
	deadline, _ := ctx.Deadline()
	opts.SetConnectTimeout(time.Until(deadline))
	if t.caCert != "" {
		opts.SetTLSConfig(brokerTLS(t.caCert, t.log, nil))
	}

	got := make(chan mqtt.Message, 8)
	opts.SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) {
		select {
		case got <- m:
		default:
		}
	})
	c := mqtt.NewClient(opts)
	if err := wait(ctx, c.Connect()); err != nil {
		return fmt.Errorf("connect as %s: %w", l.Username, err)
	}
	defer c.Disconnect(0)

	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	rpcTopic := readerrpc.RPCTopic(t.base)
	probeTopic := t.base + "/credtest/" + hex.EncodeToString(nonce)

	sub := c.SubscribeMultiple(map[string]byte{rpcTopic: 1, probeTopic: 1}, nil)
	if err := wait(ctx, sub); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	for topic, code := range sub.(*mqtt.SubscribeToken).Result() {
		if code >= 0x80 {
			return fmt.Errorf("the broker refused the subscription to %s", topic)
		}
	}

	req, _ := json.Marshal(readerrpc.Request{Method: readerrpc.MethodGetCapabilities, Params: json.RawMessage(`{"credtest":"` + hex.EncodeToString(nonce) + `"}`)})
	if err := roundTrip(ctx, c, got, rpcTopic, req); err != nil {
		return err
	}
	return roundTrip(ctx, c, got, probeTopic, []byte(`{"credtest":"`+hex.EncodeToString(nonce)+`"}`))
}

// roundTrip publishes payload to topic and waits for it to come back.
func roundTrip(ctx context.Context, c mqtt.Client, got <-chan mqtt.Message, topic string, payload []byte) error {
	if err := wait(ctx, c.Publish(topic, 1, false, payload)); err != nil {
		return fmt.Errorf("publish to %s: %w", topic, err)
	}
	for {
		select {
		case m := <-got:
			if m.Topic() == topic && bytes.Equal(m.Payload(), payload) {
				return nil
			}
		case <-ctx.Done():
			return fmt.Errorf("the new login cannot both write and read %s: its own message never came back", topic)
		}
	}
}

// wait waits for a paho token until ctx ends.
func wait(ctx context.Context, tok mqtt.Token) error {
	select {
	case <-tok.Done():
		return tok.Error()
	case <-ctx.Done():
		return errors.New("timed out")
	}
}
