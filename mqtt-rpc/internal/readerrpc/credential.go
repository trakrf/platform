package readerrpc

// MethodDaemonRotateCredential replaces the reader's broker login with one the
// caller sealed to the daemon's credential key (DaemonInfo.CredentialPubkey).
const MethodDaemonRotateCredential = "Daemon.RotateCredential"

// CodeCredentialRefused signals that a Daemon.RotateCredential request was
// refused and nothing changed: the reader still runs on its old login.
const CodeCredentialRefused = -33004

// RotateCredentialParams are the params for Daemon.RotateCredential.
// SealedPassword is base64 NaCl anonymous sealed box of the new password.
type RotateCredentialParams struct {
	Username       string `json:"username"`
	SealedPassword string `json:"sealed_password"`
	RequestID      string `json:"request_id,omitempty"`
}

// RotateCredentialResult is the reply once the new login has passed its test
// and been saved. The daemon then restarts onto it; the outcome follows on the
// retained status document's credential field.
type RotateCredentialResult struct {
	Rotated  bool   `json:"rotated"`
	Username string `json:"username"`
	At       string `json:"at"`
}

// Credential states reported in CredentialInfo.State.
const (
	// CredentialStatePending: saved, and the daemon is restarting onto it.
	CredentialStatePending = "pending"
	// CredentialStateConfirmed: the daemon answered an rpc on the new login.
	CredentialStateConfirmed = "confirmed"
	// CredentialStateRolledBack: the new login did not work in time, so the
	// daemon put the old one back.
	CredentialStateRolledBack = "rolled_back"
)

// CredentialInfo is the most recent rotation, on the retained status document.
// It never carries a password.
type CredentialInfo struct {
	Username string `json:"username"`
	State    string `json:"state"`
	At       string `json:"at"`
	Error    string `json:"error,omitempty"`
}
