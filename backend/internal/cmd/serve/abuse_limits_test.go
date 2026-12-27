package serve

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewAbuseLimits(t *testing.T) {
	for _, env := range []string{"", "test", "preview", "dev"} {
		l := newAbuseLimits(env)
		require.Nilf(t, l.auth.Signup, "APP_ENV=%q runs e2e suites; no limits", env)
		require.Nil(t, l.orgCreate)
	}

	// Fail closed: prod and anything unrecognised get every limit.
	for _, env := range []string{"prod", "production", "staging-typo"} {
		l := newAbuseLimits(env)
		require.NotNilf(t, l.auth.Signup, "APP_ENV=%q", env)
		require.NotNil(t, l.auth.SignupAttempts)
		require.NotNil(t, l.auth.Login)
		require.NotNil(t, l.auth.ForgotPassword)
		require.NotNil(t, l.auth.ChangePasswordPerCaller)
		require.NotNil(t, l.auth.ChangePasswordPerUser)
		require.NotNil(t, l.auth.ResetEmailsPerCaller)
		require.NotNil(t, l.auth.ResetEmailsPerAddress)
		require.NotNil(t, l.orgCreate)

		d := l.auth.Signup.AnonDecision()
		require.Equal(t, 10, d.PolicyQuota)
		require.Equal(t, 86400, d.PolicyWindowSec)
		d = l.orgCreate.AnonDecision()
		require.Equal(t, 3, d.PolicyQuota)
		require.Equal(t, 86400, d.PolicyWindowSec)
	}
}
