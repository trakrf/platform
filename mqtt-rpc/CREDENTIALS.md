# Sealed broker credentials (mqtt-rpcd)

A new broker password must reach the reader without passing in the clear: anyone
holding the shared broker login can subscribe to every reader's `rpc` topic.

- On first start the daemon creates an X25519 keypair. The private key is
  `/opt/trakrf/credential/key` (32 raw bytes, mode 0600, owned by root, which
  runs the daemon). It survives restarts and updates.
- `Reader.GetCapabilities` reports the public key, base64, at
  `daemon.credential_pubkey`. It is absent when the key could not be loaded;
  the daemon still starts.
- The sender seals the password with NaCl's anonymous sealed box
  (`crypto_box_seal`; Go `golang.org/x/crypto/nacl/box.SealAnonymous`) and sends
  it base64. Only this reader's daemon can open it.
- A missing or unusable key file is replaced with a new key, logged as
  `created a new credential key`. Fetch the public key again before sealing: a
  password sealed to the old key no longer opens.

The method that uses it, to change the reader's broker password, is not in this
build yet.
