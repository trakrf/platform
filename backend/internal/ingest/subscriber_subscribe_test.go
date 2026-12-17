package ingest

import (
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
)

// hungClient is a connected broker whose subscribe and unsubscribe never complete.
type hungClient struct{ mqtt.Client }

func (hungClient) IsConnected() bool { return true }
func (hungClient) Subscribe(string, byte, mqtt.MessageHandler) mqtt.Token {
	return hungToken{}
}
func (hungClient) Unsubscribe(...string) mqtt.Token { return hungToken{} }

// hungToken never completes: Wait blocks forever, WaitTimeout gives up.
type hungToken struct{ mqtt.Token }

func (hungToken) Wait() bool                     { select {} }
func (hungToken) WaitTimeout(time.Duration) bool { return false }
func (hungToken) Error() error                   { return nil }

func TestSubscribeAndUnsubscribe_GiveUpWhenTheBrokerNeverAnswers(t *testing.T) {
	old := brokerWaitTimeout
	brokerWaitTimeout = time.Millisecond
	t.Cleanup(func() { brokerWaitTimeout = old })

	for name, call := range map[string]func(*Subscriber){
		"subscribe":   func(s *Subscriber) { s.Subscribe("t1") },
		"unsubscribe": func(s *Subscriber) { s.Unsubscribe("t1") },
	} {
		t.Run(name, func(t *testing.T) {
			var buf lockedBuffer
			s := &Subscriber{client: hungClient{}, log: zerolog.New(&buf)}
			done := make(chan struct{})
			go func() { call(s); close(done) }()

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("the call still waits for the broker")
			}
			assert.Contains(t, buf.String(), `"level":"error"`)
			assert.Contains(t, buf.String(), `"error":"context deadline exceeded"`)
			assert.Contains(t, buf.String(), `"message":"`+name+` failed"`)
		})
	}
}
