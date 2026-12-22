package controlmodels

import "nighttroop.t1d.nz/utils/security"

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
	// CanPromote is whether its state lets an admin promote it to primary (security.GenerationStates)
	CanPromote bool `json:"can_promote"`
	// EncryptionKeyPrefixes are how the stored secrets its encryption key encrypted start, which every one shows
	EncryptionKeyPrefixes []string `json:"encryption_key_prefixes"`
	// Secrets is how many stored secrets its encryption key encrypted
	Secrets int64 `json:"secrets"`
}

// Keys is what the control plane's Keys page shows: the generations, KEY_SETS first, and how far the stored secrets
// have moved to the primary generation
type Keys struct {
	Generations []KeyGeneration `json:"generations"`
	// All are the stored secrets, Control those of no site, and Sites those of every site
	All     KeySecrets `json:"all"`
	Control KeySecrets `json:"control"`
	Sites   KeySecrets `json:"sites"`
	// SitesTotal are the sites that have stored secrets, and SitesDone those with every one under the primary
	SitesTotal int64 `json:"sites_total"`
	SitesDone  int64 `json:"sites_done"`
	// SitesToMove are the first 50 sites that have stored secrets not under the primary
	SitesToMove []KeySecrets `json:"sites_to_move"`
	// UnreadableSecrets are the stored secrets that no generation decrypts, which are not moved
	UnreadableSecrets int64 `json:"unreadable_secrets"`
	// Migration is the last move of stored secrets to the primary since the server started, nil with none
	Migration *security.KeyMigration `json:"migration"`
}

// KeySecrets is how many stored secrets a site, or a group of them, has, and how many the primary generation encrypted
type KeySecrets struct {
	SiteID       string `json:"site_id,omitempty"`
	Secrets      int64  `json:"secrets"`
	UnderPrimary int64  `json:"under_primary"`
}

// Percent is the share that the primary generation encrypted, 100 with none stored
func (k KeySecrets) Percent() int64 {
	if k.Secrets == 0 {
		return 100
	}
	return k.UnderPrimary * 100 / k.Secrets
}
