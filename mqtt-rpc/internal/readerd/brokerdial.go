package readerd

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"
)

// dialLogEvery is the time between two lines for the same outage. A two day
// outage then gives some hundreds of lines, not one and not one per attempt.
const dialLogEvery = 5 * time.Minute

// dialLog reports the attempts to open a connection to the broker that failed:
// the first one, then one line each dialLogEvery, each with the count since
// the last connection. paho reports them to its debug log only.
type dialLog struct {
	log *zerolog.Logger
	now func() time.Time

	mu     sync.Mutex
	failed int       // since the last connection
	last   time.Time // when the last line was written
}

func (l *dialLog) failure(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failed++
	now := l.now()
	if l.failed > 1 && now.Sub(l.last) < dialLogEvery {
		return
	}
	l.last = now
	l.log.Warn().Err(err).Int("failed_attempts", l.failed).Msg("cannot connect to the broker; trying again")
}

func (l *dialLog) connected() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed > 0 {
		l.log.Info().Int("failed_attempts", l.failed).Msg("connected to the broker after failed attempts")
	}
	l.failed = 0
}

// open is the daemon's paho.OpenConnectionFunc. It reports each failure to the
// dialLog, which paho's own dial cannot do.
func (l *dialLog) open(uri *url.URL, o mqtt.ClientOptions) (net.Conn, error) {
	conn, err := openBroker(uri, o)
	if err != nil {
		l.failure(err)
	}
	return conn, err
}

// openBroker opens the connection as paho does for these schemes, and puts the
// address that the name resolved to in each error. Go's dial errors have it;
// a TLS handshake error does not, so the handshake is a step of its own.
//
// Known limits: no websocket, no unix socket and no all_proxy, which the
// readers do not use.
// A broker that opens the connection and then refuses the login is not seen
// here; paho gives that error to no callback.
func openBroker(uri *url.URL, o mqtt.ClientOptions) (net.Conn, error) {
	var secure bool
	switch uri.Scheme {
	case "mqtt", "tcp":
	case "mqtts", "ssl", "tls", "mqtt+ssl", "tcps":
		secure = true
	default:
		return nil, fmt.Errorf("readerd: broker URL scheme %q is not supported", uri.Scheme)
	}
	// One time limit for the dial and the handshake, as in tls.DialWithDialer.
	ctx := context.Background()
	if t := o.Dialer.Timeout; t != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t)
		defer cancel()
	}
	raw, err := o.Dialer.DialContext(ctx, "tcp", uri.Host)
	if err != nil || !secure {
		return raw, err
	}
	cfg := o.TLSConfig.Clone() // nil for a TLS broker with no bundle: the system roots
	if cfg == nil {
		cfg = &tls.Config{}
	}
	if cfg.ServerName == "" {
		cfg.ServerName = uri.Hostname()
	}
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("tls handshake with %s: %w", raw.RemoteAddr(), err)
	}
	return conn, nil
}
