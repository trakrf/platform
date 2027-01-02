package readerd

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"
)

func TestDialLog_FirstFailureThenOneLineEachInterval(t *testing.T) {
	var logs bytes.Buffer
	log := zerolog.New(&logs)
	now := time.Unix(1_700_000_000, 0)
	l := &dialLog{log: &log, now: func() time.Time { return now }}
	lines := func() []string {
		t.Helper()
		out := strings.Split(strings.TrimSpace(logs.String()), "\n")
		logs.Reset()
		if out[0] == "" {
			return nil
		}
		return out
	}
	boom := errors.New("dial tcp 10.0.0.1:8883: i/o timeout")

	l.failure(boom)
	got := lines()
	if len(got) != 1 || !strings.Contains(got[0], `"failed_attempts":1`) || !strings.Contains(got[0], "10.0.0.1:8883") {
		t.Fatalf("first failure: got %q, want one line with the count 1 and the error", got)
	}

	// Nine more in the next 4 min 30 s: no line.
	for i := 0; i < 9; i++ {
		now = now.Add(30 * time.Second)
		l.failure(boom)
	}
	if got := lines(); got != nil {
		t.Fatalf("inside the interval: got %q, want no line", got)
	}

	now = now.Add(30 * time.Second) // 5 min after the first line
	l.failure(boom)
	got = lines()
	if len(got) != 1 || !strings.Contains(got[0], `"failed_attempts":11`) {
		t.Fatalf("after the interval: got %q, want one line with the count 11", got)
	}

	l.connected()
	got = lines()
	if len(got) != 1 || !strings.Contains(got[0], `"level":"info"`) || !strings.Contains(got[0], `"failed_attempts":11`) {
		t.Fatalf("connected: got %q, want one info line with the count 11", got)
	}

	// A new outage starts at 1 and logs at once, inside the old interval.
	l.failure(boom)
	got = lines()
	if len(got) != 1 || !strings.Contains(got[0], `"failed_attempts":1`) {
		t.Fatalf("new outage: got %q, want one line with the count 1", got)
	}
}

func TestDialLog_ConnectedWithNoFailureIsSilent(t *testing.T) {
	var logs bytes.Buffer
	log := zerolog.New(&logs)
	l := &dialLog{log: &log, now: time.Now}
	l.connected()
	if logs.Len() != 0 {
		t.Fatalf("got %q, want no line", logs.String())
	}
}

func brokerURL(t *testing.T, scheme, host string) *url.URL {
	t.Helper()
	u, err := url.Parse(scheme + "://" + host)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestOpenBroker_ConnectsPlainAndTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	host := srv.Listener.Addr().String()

	o := mqtt.NewClientOptions()
	conn, err := openBroker(brokerURL(t, "mqtt", host), *o)
	if err != nil {
		t.Fatalf("plain: %v", err)
	}
	_ = conn.Close()

	// The server name comes from the URL, as with paho's own dial.
	o.SetTLSConfig(srv.Client().Transport.(*http.Transport).TLSClientConfig)
	conn, err = openBroker(brokerURL(t, "mqtts", host), *o)
	if err != nil {
		t.Fatalf("tls: %v", err)
	}
	_ = conn.Close()
}

func TestOpenBroker_ErrorHoldsTheResolvedAddress(t *testing.T) {
	// A listener that is not a TLS server: the handshake fails after the
	// connection opens, and that error alone has no address.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	addr := ln.Addr().String()
	_, port, _ := net.SplitHostPort(addr)

	o := mqtt.NewClientOptions()
	_, err = openBroker(brokerURL(t, "mqtts", "localhost:"+port), *o)
	if err == nil || !strings.Contains(err.Error(), addr) {
		t.Fatalf("tls handshake: got %v, want an error that holds %s", err, addr)
	}

	_ = ln.Close()
	_, err = openBroker(brokerURL(t, "mqtt", addr), *o)
	if err == nil || !strings.Contains(err.Error(), addr) {
		t.Fatalf("refused: got %v, want an error that holds %s", err, addr)
	}
}

func TestOpenBroker_UnknownSchemeIsAnError(t *testing.T) {
	if _, err := openBroker(brokerURL(t, "ws", "127.0.0.1:1"), *mqtt.NewClientOptions()); err == nil {
		t.Fatal("got no error")
	}
}

func TestDialLog_OpenReportsTheFailure(t *testing.T) {
	var logs bytes.Buffer
	log := zerolog.New(&logs)
	l := &dialLog{log: &log, now: time.Now}
	if _, err := l.open(brokerURL(t, "ws", "127.0.0.1:1"), *mqtt.NewClientOptions()); err == nil {
		t.Fatal("got no error")
	}
	if !strings.Contains(logs.String(), "cannot connect to the broker") {
		t.Fatalf("got %q, want the failure line", logs.String())
	}
}
