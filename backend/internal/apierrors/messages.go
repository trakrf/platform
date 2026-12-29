package apierrors

const (
	InvalidJSON      = "Invalid JSON"
	ValidationFailed = "Validation failed"
	MethodNotAllowed = "Method not allowed"
	InternalError    = "Internal server error"
)

const (
	AssetCreateFailed     = "Failed to create asset"
	AssetUpdateInvalidID  = "Invalid Asset ID: %s"
	AssetUpdateInvalidReq = "Invalid Request"
	AssetUpdateFailed     = "Failed to update asset"
	AssetGetInvalidID     = "Invalid Asset ID: %s"
	AssetGetFailed        = "Failed to get asset"
	AssetNotFound         = "Asset not found"
	AssetDeleteInvalidID  = "Invalid Asset ID: %s"
	AssetDeleteFailed     = "Failed to delete asset"
	AssetListFailed       = "Failed to list assets"
	AssetCountFailed      = "Failed to count assets"
)

// Bulk import error messages
const (
	BulkImportJobInvalidID        = "Invalid job ID format"
	BulkImportJobMissingOrg       = "Missing org context"
	BulkImportJobFailedToRetrieve = "Failed to retrieve job"
	BulkImportJobNotFound         = "Job not found or does not belong to your org"
	BulkImportUploadMissingOrg    = "Missing org context"
	BulkImportUploadFailedToParse = "Failed to parse multipart form"
	BulkImportUploadMissingFile   = "Missing or invalid 'file' field"
	BulkImportUploadFailed        = "Upload failed"
)

const (
	AuthSignupEmailExists        = "Email already exists"
	AuthSignupOrgIdentifierTaken = "Organization identifier already taken"
	AuthSignupFailed             = "Failed to signup"
	// AuthSignupEnvBlocked is returned (403) when self-service signup is blocked
	// on a non-prod environment (TRA-970). Random visitors are redirected to the
	// production site; explicitly-invited users are unaffected.
	AuthSignupEnvBlocked = "Self-service signup isn't available on this site. Please sign up at https://app.trakrf.id"
	AuthLoginFailed      = "Failed to login"
)

// Password reset error messages
const (
	AuthForgotPasswordInvalidJSON = "Invalid JSON"
	AuthForgotPasswordValidation  = "Validation failed"
	AuthForgotPasswordFailed      = "Failed to process request"
	AuthResetPasswordInvalidJSON  = "Invalid JSON"
	AuthResetPasswordValidation   = "Validation failed"
	AuthResetPasswordInvalidToken = "Invalid or expired reset link"
	AuthResetPasswordFailed       = "Failed to reset password"

	AuthChangePasswordWrongCurrent = "Current password is incorrect"
	AuthChangePasswordUnchanged    = "New password must be different from your current password"
	AuthChangePasswordTooLong      = "New password is too long. Use at most 72 characters, fewer with accents or emoji."
	AuthChangePasswordFailed       = "Failed to change password"

	AuthRefreshFailed = "Failed to refresh session"
)

const (
	UserListFailed           = "Failed to list users"
	UserGetInvalidID         = "Invalid user ID"
	UserGetFailed            = "Failed to get user"
	UserNotFound             = "User not found"
	UserUpdateInvalidID      = "Invalid user ID"
	UserUpdateInvalidJSON    = "Invalid JSON"
	UserUpdateValidationFail = "Validation failed"
	UserUpdateEmailExists    = "Email already exists"
	// TRA-958: the domain does not resolve or publishes no mail route, so this
	// address could never receive the sign-in mail it is about to become.
	UserUpdateEmailUndeliverable = "That email domain can't receive mail — check the address for a typo"
	UserUpdateFailed             = "Failed to update user"
	UserUpdateNotFound           = "User not found"
	UserDeleteInvalidID          = "Invalid user ID"
	UserDeleteNotFound           = "User not found"
	UserDeleteFailed             = "Failed to delete user"
)

const (
	LocationCreateFailed     = "Failed to create location"
	LocationUpdateInvalidID  = "Invalid Location ID: %s"
	LocationUpdateInvalidReq = "Invalid Request"
	LocationUpdateFailed     = "Failed to update location"
	LocationGetInvalidID     = "Invalid Location ID: %s"
	LocationGetFailed        = "Failed to get location"
	LocationNotFound         = "Location not found"
	LocationDeleteInvalidID  = "Invalid Location ID: %s"
	LocationDeleteFailed     = "Failed to delete location"
	LocationListFailed       = "Failed to list locations"
	LocationCountFailed      = "Failed to count locations"
)

// Lookup error messages
const (
	LookupFailed   = "Failed to lookup tag"
	LookupNotFound = "No entity found with this tag"
)

// Organization error messages
const (
	OrgListFailed           = "Failed to list organizations"
	OrgGetInvalidID         = "Invalid organization ID"
	OrgGetFailed            = "Failed to get organization"
	OrgNotFound             = "Organization not found"
	OrgCreateInvalidJSON    = "Invalid JSON"
	OrgCreateValidationFail = "Validation failed"
	OrgCreateFailed         = "Failed to create organization"
	OrgUpdateInvalidID      = "Invalid organization ID"
	OrgUpdateInvalidJSON    = "Invalid JSON"
	OrgUpdateValidationFail = "Validation failed"
	OrgUpdateFailed         = "Failed to update organization"
	OrgUpdateNotFound       = "Organization not found"
	OrgDeleteInvalidID      = "Invalid organization ID"
	OrgDeleteInvalidJSON    = "Invalid JSON"
	OrgDeleteNameMismatch   = "Organization name does not match"
	OrgDeleteFailed         = "Failed to delete organization"
	OrgDeleteNotFound       = "Organization not found"
	OrgNotMember            = "You are not a member of this organization"
	OrgSetCurrentFailed     = "Failed to set current organization"
	// TRA-1027 superadmin capability grant management.
	OrgCapabilitiesFailed       = "Failed to read organization capabilities"
	OrgCapabilitiesUpdateFailed = "Failed to update organization capabilities"
	WaitingAlertsListFailed     = "Failed to list waiting alerts"
	WaitingAlertsStopFailed     = "Failed to stop waiting alerts"
	WaitingAlertsUnavailable    = "Waiting alerts are not available"
)

// Member management error messages
const (
	MemberListFailed           = "Failed to list members"
	MemberAddFailed            = "Failed to add member"
	MemberAddNoAccount         = "No account found for %s. They need to sign up first."
	MemberAddInviteInstead     = "Email is set up here. Send an invitation instead."
	MemberUpdateInvalidID      = "Invalid user ID"
	MemberUpdateInvalidJSON    = "Invalid JSON"
	MemberUpdateValidationFail = "Validation failed"
	MemberUpdateFailed         = "Failed to update member role"
	MemberNotFound             = "Member not found"
	MemberRemoveFailed         = "Failed to remove member"
	MemberLastAdmin            = "Cannot remove or demote the last admin"
	MemberSelfRemoval          = "Cannot remove yourself"
	MemberInvalidRole          = "Invalid role"
)

// Inventory error messages
const (
	InventorySaveFailed    = "Failed to save inventory"
	InventorySaveForbidden = "Location or assets not accessible"
)

// Report error messages
const (
	ReportCurrentLocationsFailed = "Failed to list current locations"
	ReportCurrentLocationsCount  = "Failed to count current locations"
	ReportAssetHistoryFailed     = "Failed to get asset history"
	ReportAssetHistoryCount      = "Failed to count asset history"
	ReportAssetNotFound          = "Asset not found"
	ReportInvalidAssetID         = "Invalid asset ID: %s"
	ReportInvalidDateFormat      = "Invalid date format"
)

// Invitation error messages
const (
	InvitationListFailed          = "Failed to list invitations"
	InvitationCreateInvalidJSON   = "Invalid JSON"
	InvitationCreateValidation    = "Validation failed"
	InvitationCreateFailed        = "Failed to create invitation"
	InvitationAlreadyMember       = "%s is already a member of this organization"
	InvitationAlreadyPending      = "An invitation is already pending for %s"
	InvitationNotFound            = "Invitation not found"
	InvitationCancelFailed        = "Failed to cancel invitation"
	InvitationResendFailed        = "Failed to resend invitation"
	InvitationInvalidID           = "Invalid invitation ID"
	InvitationExpired             = "This invitation has expired"
	InvitationCancelled           = "This invitation has been cancelled"
	InvitationAcceptInvalidJSON   = "Invalid JSON"
	InvitationAcceptValidation    = "Validation failed"
	InvitationAcceptFailed        = "Failed to accept invitation"
	InvitationAcceptAlreadyMember = "You are already a member of this organization"
	InvitationAcceptAlreadyUsed   = "This invitation has already been accepted"
	InvitationAcceptEmailMismatch = "This invitation was sent to %s"
	InvitationInvalidToken        = "Invalid invitation token"
	InvitationInfoFailed          = "Failed to get invitation info"
	InvitationInfoMissingToken    = "Invitation token is required"

	// Signup with invitation error messages
	SignupInvitationEmailMismatch = "This invitation was sent to %s. Please sign up with that email address."
)
