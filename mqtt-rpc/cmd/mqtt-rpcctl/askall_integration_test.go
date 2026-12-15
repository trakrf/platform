package main

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// Runs against the broker from internal/readerd/testdata/mosquitto, and is
// skipped unless MQTTRPC_IT_BROKER names it; see CREDENTIALS.md.

// answerer answers every GetCapabilities on the reader's rpc topic with key,
// after delay, as the real daemon or a forger would.
func answerer(t *testing.T, broker, id, key string, delay time.Duration) {
	t.Helper()
	c := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(broker).SetClientID(id).
		SetUsername("it-a").SetPassword("it-pass-a"))
	if tok := c.Connect(); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("connect %s: %v", id, tok.Error())
	}
	t.Cleanup(func() { c.Disconnect(0) })
	tok := c.Subscribe("trakrf.id/it-reader/rpc", 1, func(c mqtt.Client, m mqtt.Message) {
		var req readerrpc.Request
		if json.Unmarshal(m.Payload(), &req) != nil || req.Src == "" {
			return
		}
		caps, _ := json.Marshal(readerrpc.Capabilities{Daemon: &readerrpc.DaemonInfo{CredentialPubkey: key}})
		out, _ := json.Marshal(readerrpc.Response{ID: req.ID, Dst: req.Src, Result: caps})
		go func() {
			time.Sleep(delay)
			c.Publish(req.Src, 1, false, out)
		}()
	})
	if !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("subscribe %s: %v", id, tok.Error())
	}
}

func TestIntegration_RotateRefusesWhenSomeoneElseAnswersToo(t *testing.T) {
	broker := os.Getenv("MQTTRPC_IT_BROKER")
	if broker == "" {
		t.Skip("MQTTRPC_IT_BROKER not set; see CREDENTIALS.md")
	}
	u, _ := url.Parse(broker)
	u.User = url.UserPassword("it-cloud", "it-pass-cloud")
	t.Setenv("MQTT_URL", u.String())

	answerer(t, broker, "it-forger", keyB, 0)                    // first, with its own key
	answerer(t, broker, "it-daemon", keyA, 500*time.Millisecond) // the real one, a little later

	answers, err := askAll("trakrf.id/it-reader", "", readerrpc.MethodGetCapabilities, nil, 10*time.Second, answerLinger)
	if err != nil {
		t.Fatal(err)
	}
	if len(answers) != 2 {
		t.Fatalf("got %d answers, want both", len(answers))
	}
	if _, err := oneAnswer(answers); err == nil || !strings.Contains(err.Error(), "two different") {
		t.Fatalf("err = %v, want two different keys refused", err)
	}
}
