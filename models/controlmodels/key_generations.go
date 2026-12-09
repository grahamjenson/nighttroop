package controlmodels

// KeyGeneration is one generation of keys the server has, as the control plane's Keys page shows it. It has no key.
type KeyGeneration struct {
	Name string `json:"name"`
	// EnvVar is the variable the generation is read from
	EnvVar string `json:"env_var"`
	// Primary is whether it encrypts and signs
	Primary bool `json:"primary"`
	// Replica is whether its key is the one the control DB's replica is encrypted with
	Replica bool `json:"replica"`
	// Disabled is whether the control DB records it as no longer read: it cannot be promoted
	Disabled bool `json:"disabled"`
	// EncryptionKeyPrefixes are how the stored secrets its encryption key encrypted start, which every one shows
	EncryptionKeyPrefixes []string `json:"encryption_key_prefixes"`
}
