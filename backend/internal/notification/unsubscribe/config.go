package unsubscribe

import (
	"errors"
	"os"
)

// LinksFromEnv reads the app's public address and the signing secret. Every
// alert email carries an unsubscribe link, so with alert email on both are
// required and the server refuses to start without them. With it off, it
// returns nil and nothing is mounted.
func LinksFromEnv(emailEnabled bool) (*Links, error) {
	if !emailEnabled {
		return nil, nil
	}
	baseURL := os.Getenv("NOTIFICATION_PUBLIC_URL")
	secret := os.Getenv("NOTIFICATION_UNSUBSCRIBE_SECRET")
	if baseURL == "" {
		return nil, errors.New("NOTIFICATION_PUBLIC_URL is required when NOTIFICATION_EMAIL_ENABLED is true")
	}
	if secret == "" {
		return nil, errors.New("NOTIFICATION_UNSUBSCRIBE_SECRET is required when NOTIFICATION_EMAIL_ENABLED is true")
	}
	return NewLinks(baseURL, secret)
}
