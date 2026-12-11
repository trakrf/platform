// Package unsubscribe makes and checks the links that let someone stop alert
// emails without an account.
package unsubscribe

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

const (
	// OneClickPath is the address a mail provider's own Unsubscribe button uses.
	OneClickPath = "/api/v1/notifications/unsubscribe/one-click"

	minSecretLength = 32
	maxTokenLength  = 128
)

// Links signs and verifies unsubscribe links. A link names one delivery, which
// in turn gives the address and asset, so it holds no personal data. Links do
// not expire, and changing the secret breaks every link already sent.
type Links struct {
	base   string
	secret []byte
}

// NewLinks takes the app's public address, such as https://app.example.com,
// and the signing secret. Errors never contain either value.
func NewLinks(baseURL, secret string) (*Links, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("unsubscribe links need the app's public address, with no path")
	}
	if len(secret) < minSecretLength {
		return nil, errors.New("unsubscribe link secret must be at least 32 characters")
	}
	return &Links{base: u.Scheme + "://" + u.Host, secret: []byte(secret)}, nil
}

// Token is always the same for a delivery: a retry must send an identical
// email, or the provider refuses it.
func (l *Links) Token(orgID int, deliveryID int64) string {
	ids := strconv.Itoa(orgID) + "." + strconv.FormatInt(deliveryID, 10)
	return ids + "." + base64.RawURLEncoding.EncodeToString(l.sign(ids))
}

// Verify returns the delivery a token names; ok is false unless we signed it.
func (l *Links) Verify(token string) (orgID int, deliveryID int64, ok bool) {
	if len(token) > maxTokenLength {
		return 0, 0, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0, 0, false
	}
	orgID, orgErr := strconv.Atoi(parts[0])
	deliveryID, deliveryErr := strconv.ParseInt(parts[1], 10, 64)
	if orgErr != nil || deliveryErr != nil || !hmac.Equal([]byte(token), []byte(l.Token(orgID, deliveryID))) {
		return 0, 0, false
	}
	return orgID, deliveryID, true
}

// PageURL opens the page where the person chooses what to stop.
func (l *Links) PageURL(token string) string {
	return l.base + "/#unsubscribe?token=" + url.QueryEscape(token)
}

// OneClickURL goes in the email's List-Unsubscribe header.
func (l *Links) OneClickURL(token string) string {
	return l.base + OneClickPath + "?token=" + url.QueryEscape(token)
}

func (l *Links) sign(ids string) []byte {
	mac := hmac.New(sha256.New, l.secret)
	mac.Write([]byte("notification-unsubscribe/v1:" + ids))
	return mac.Sum(nil)
}
