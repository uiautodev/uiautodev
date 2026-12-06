package pluginsign

import (
	"crypto/ed25519"
	"encoding/base64"
)

// officialPublicKeys maps signature key ids to the keys embedded in the client.
// Rotating the signing key means adding the new public key here and keeping the
// old one until every supported release has been updated.
var officialPublicKeys = map[string]ed25519.PublicKey{
	"uiautodev-2026": mustPublicKey("DbTuho/7bBHzCUGe4rRmmXDv08tBzhF5NRVIYsLn8fs="),
}

// OfficialKeys returns the embedded official public keys. Callers must not
// mutate the returned map.
func OfficialKeys() map[string]ed25519.PublicKey {
	return officialPublicKeys
}

func mustPublicKey(encoded string) ed25519.PublicKey {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		panic("invalid official plugin public key: " + err.Error())
	}
	if len(raw) != ed25519.PublicKeySize {
		panic("invalid official plugin public key length")
	}
	return ed25519.PublicKey(raw)
}
