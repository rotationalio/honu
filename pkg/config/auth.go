package config

import (
	"time"

	"go.rtnl.ai/confire"
)

// Default lifetimes for tokens and signing keys.
const (
	DefaultTokenLifetime = 1 * time.Hour
	DefaultKeyLeadTime   = 24 * time.Hour
	DefaultKeyLifetime   = 16 * 24 * time.Hour
)

// AuthConfig configures authentication for the replica.
//
// AdminUsername and AdminPassword create the bootstrap admin user when the users
// collection is empty, so that a fresh replica can be managed. Both must be set
// together, or neither. TokenLifetime is how long an issued token is valid, and
// KeyLeadTime is how long before a signing key is used that its successor is created,
// so that the successor replicates to other replicas before it is needed. KeyLifetime
// is how long a signing key is valid, and it must be longer than KeyLeadTime. A zero
// duration uses the default, as with MaxDocumentSize.
type AuthConfig struct {
	AdminUsername string        `split_words:"true" desc:"username of the bootstrap admin user, created when no users exist"`
	AdminPassword string        `split_words:"true" desc:"password of the bootstrap admin user; set together with the admin username"`
	TokenLifetime time.Duration `split_words:"true" default:"1h" desc:"how long an issued token is valid"`
	KeyLeadTime   time.Duration `split_words:"true" default:"24h" desc:"how long before a signing key is used its successor is created, so it can replicate first"`
	KeyLifetime   time.Duration `split_words:"true" default:"384h" desc:"how long a signing key is valid; must be longer than the key lead time"`
}

// Validate checks the authentication configuration. The admin username and password
// must be set together, and the lifetimes must not be negative.
func (a AuthConfig) Validate() (err error) {
	if a.AdminUsername != "" && a.AdminPassword == "" {
		err = confire.Join(err, confire.Invalid("auth", "adminPassword", "must be set when the admin username is set"))
	}

	if a.AdminPassword != "" && a.AdminUsername == "" {
		err = confire.Join(err, confire.Invalid("auth", "adminUsername", "must be set when the admin password is set"))
	}

	if a.TokenLifetime < 0 {
		err = confire.Join(err, confire.Invalid("auth", "tokenLifetime", "must not be negative"))
	}

	if a.KeyLeadTime < 0 {
		err = confire.Join(err, confire.Invalid("auth", "keyLeadTime", "must not be negative"))
	}

	if a.KeyLifetime < 0 {
		err = confire.Join(err, confire.Invalid("auth", "keyLifetime", "must not be negative"))
	}

	// The lifetime is compared with the lead time only when both are valid, so that a
	// negative value is reported once, against its own field.
	if a.KeyLifetime >= 0 && a.KeyLeadTime >= 0 && a.GetKeyLifetime() <= a.GetKeyLeadTime() {
		err = confire.Join(err, confire.Invalid("auth", "keyLifetime", "must be longer than the key lead time"))
	}
	return err
}

// Returns the token lifetime, or DefaultTokenLifetime if it is not set, for a Config
// that is constructed directly rather than loaded from the environment.
func (a AuthConfig) GetTokenLifetime() time.Duration {
	if a.TokenLifetime == 0 {
		return DefaultTokenLifetime
	}
	return a.TokenLifetime
}

// Returns the key lead time, or DefaultKeyLeadTime if it is not set, for a Config that
// is constructed directly rather than loaded from the environment.
func (a AuthConfig) GetKeyLeadTime() time.Duration {
	if a.KeyLeadTime == 0 {
		return DefaultKeyLeadTime
	}
	return a.KeyLeadTime
}

// Returns the key lifetime, or DefaultKeyLifetime if it is not set, for a Config that is
// constructed directly rather than loaded from the environment.
func (a AuthConfig) GetKeyLifetime() time.Duration {
	if a.KeyLifetime == 0 {
		return DefaultKeyLifetime
	}
	return a.KeyLifetime
}
