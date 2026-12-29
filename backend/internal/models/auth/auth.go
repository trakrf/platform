package auth

import "github.com/trakrf/platform/backend/internal/models/user"

// SignupRequest for POST /api/v1/auth/signup
//
// OrgName and the contact fields (Name, Phone, Website) are required only for
// self-service signup — i.e. when InvitationToken is not provided. Invitation-
// based signup joins an existing org and supplies none of them (TRA-971).
type SignupRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required,min=8"`
	OrgName  string `json:"org_name" validate:"required_without=InvitationToken,omitempty,min=2,max=100"`
	Name     string `json:"name" validate:"required_without=InvitationToken,omitempty,min=1,max=255"`
	Phone    string `json:"phone" validate:"required_without=InvitationToken,omitempty,min=3,max=50"`
	Website  string `json:"website" validate:"required_without=InvitationToken,omitempty,min=3,max=255"`
	// AcknowledgeNonProd lets a caller deliberately opt into self-service signup on
	// a non-prod environment (TRA-970). It is not a security control — it is a
	// "you meant to do this on a throwaway sandbox" speed bump. Ignored on prod.
	AcknowledgeNonProd bool    `json:"acknowledge_non_prod,omitempty"`
	InvitationToken    *string `json:"invitation_token,omitempty"`
}

// LoginRequest for POST /api/v1/auth/login
type LoginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
}

// AuthResponse contains an access JWT, a refresh token, the access TTL in
// seconds, and the user record. Returned from signup and login.
//
// Shape parallels OAuth2: access_token is the short-lived bearer (JWT);
// refresh_token is an opaque rotating secret to exchange via /auth/refresh
// when the access JWT expires.
type AuthResponse struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresIn    int       `json:"expires_in"`
	User         user.User `json:"user"`
}

// RefreshRequest is the body for POST /api/v1/auth/refresh.
type RefreshRequest struct {
	RefreshToken string `json:"refresh_token" validate:"required"`
}

// RefreshResponse is the body returned by POST /api/v1/auth/refresh.
// Same fields as AuthResponse minus the user record (the caller already has it).
type RefreshResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// LogoutRequest is the body for POST /api/v1/auth/logout. The access JWT
// authenticates the caller; the refresh_token is the rotating secret to
// revoke server-side.
type LogoutRequest struct {
	RefreshToken string `json:"refresh_token" validate:"required"`
}

// ForgotPasswordRequest for POST /api/v1/auth/forgot-password
type ForgotPasswordRequest struct {
	Email    string `json:"email" validate:"required,email"`
	ResetURL string `json:"reset_url" validate:"required,url"`
}

// ResetPasswordRequest for POST /api/v1/auth/reset-password
type ResetPasswordRequest struct {
	Token    string `json:"token" validate:"required"`
	Password string `json:"password" validate:"required,min=8"`
}

// ChangePasswordRequest for PUT /api/v1/auth/password (TRA-1130). The caller
// is authenticated by JWT; current_password re-proves possession before the
// rotation, so a hijacked session cannot silently take over the account.
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password" validate:"required"`
	NewPassword     string `json:"new_password" validate:"required,min=8"`
}

// ChangePasswordResponse carries a fresh token pair: the change revokes every
// refresh token the user holds, the caller's included.
type ChangePasswordResponse struct {
	Message      string `json:"message"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// MessageResponse for simple success/error messages
type MessageResponse struct {
	Message string `json:"message"`
}

// TokenRequest is the body for POST /api/v1/oauth/token. The OAuth2 grant is
// selected by grant_type; the remaining fields are conditionally required.
type TokenRequest struct {
	GrantType    string `json:"grant_type" validate:"required,oneof=client_credentials refresh_token" example:"client_credentials"`
	ClientID     string `json:"client_id,omitempty" example:"6f1c2a8e-7d3b-4e90-9a11-2c4d5e6f7a8b"`
	ClientSecret string `json:"client_secret,omitempty" example:"trakrf_9f8e7d6c5b4a39281706f5e4d3c2b1a0ffeeddccbbaa99887766554433221100"`
	RefreshToken string `json:"refresh_token,omitempty" example:"f3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
}

// TokenResponse is the OAuth2 token grant result for the public API.
type TokenResponse struct {
	AccessToken  string `json:"access_token" example:"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.short-lived-access-jwt"`
	RefreshToken string `json:"refresh_token" example:"f3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
	TokenType    string `json:"token_type" example:"Bearer"`
	ExpiresIn    int    `json:"expires_in" example:"900"`
}

// InvitationInfoResponse for GET /api/v1/auth/invitation-info
type InvitationInfoResponse struct {
	OrgName       string  `json:"org_name"`
	OrgIdentifier string  `json:"org_identifier"`
	Role          string  `json:"role"`
	Email         string  `json:"email"`
	UserExists    bool    `json:"user_exists"`
	InviterName   *string `json:"inviter_name,omitempty"`
}
