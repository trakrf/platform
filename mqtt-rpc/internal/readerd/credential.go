package readerd

import "github.com/trakrf/platform/mqtt-rpc/internal/credential"

// SetCredentialKey sets the key a new broker password is sealed to, and
// advertises its public half in Reader.GetCapabilities. Call before Start.
func (d *Daemon) SetCredentialKey(k *credential.Key) { d.credKey = k }
