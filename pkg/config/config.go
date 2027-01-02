package config

import (
	"time"

	"go.rtnl.ai/confire"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/x/region"
)

// All environment variables will have this prefix unless otherwise defined in struct
// tags. For example, the conf.BindAddr environment variable will be HONU_BIND_ADDR
// because of this prefix and the split_words struct tag in the conf below.
const Prefix = "honu"

// DefaultMaxDocumentSize is the largest object document, in bytes, that the server
// accepts in a request body if MaxDocumentSize is not set: 16 MiB.
const DefaultMaxDocumentSize int64 = 16 << 20

// Config contains all of the configuration parameters for an honudb instance and is
// loaded from the environment or a configuration file with reasonable defaults for
// values that are omitted. The Config should be validated in preparation for running
// the honudb instance to ensure that all server operations work as expected.
type Config struct {
	// The logger config is embedded (rather than a named field) so that confire uses
	// the honu prefix for its environment variables, e.g. HONU_LOG_LEVEL.
	logger.Config
	PID          uint32        `required:"true" desc:"the unique process id for the local replica (must not be 0)"`
	Region       region.Region `required:"true" desc:"the region the local replica runs in, by name (e.g. gcp-us-east-1b) or code"`
	Maintenance  bool          `default:"false" desc:"if true, the replica will start in maintenance mode"`
	BindAddr     string        `split_words:"true" default:":3264" desc:"the ip address and port to bind the honu database server on"`
	ReadTimeout  time.Duration `split_words:"true" default:"20s" desc:"amount of time allowed to read request headers before server decides the request is too slow"`
	WriteTimeout time.Duration `split_words:"true" default:"20s" desc:"maximum amount of time before timing out a write to a response"`
	IdleTimeout  time.Duration `split_words:"true" default:"10m" desc:"maximum amount of time to wait for the next request while keep alives are enabled"`

	// The size limit applies to object documents; management payloads such as
	// collection metadata are limited separately by mime.MaxPayloadSize.
	MaxDocumentSize int64 `split_words:"true" default:"16777216" desc:"maximum size in bytes of an object document in a request body (0 uses the 16 MiB default)"`

	// How other replicas connect to the local replica, and the peers that it knows of before it
	// has synced. See LoadBootstrapPeers for the format of the file.
	Name           string   `desc:"the name of the local replica in the list of peers (default: the hostname)"`
	AdvertiseAddr  []string `split_words:"true" desc:"comma separated addresses (host or host:port) that other replicas connect to the local replica on; if unset they are discovered"`
	BootstrapPeers string   `split_words:"true" desc:"path to a JSON file that lists known peers"`
	Cluster        string   `desc:"name of the cluster the local replica runs in, such as a kubernetes cluster, shared by the replicas that can use its cluster addresses"`
	Network        string   `desc:"name of the private network the local replica is on, such as a VPC, shared by the replicas that can use its private addresses"`

	Store  StoreConfig
	Backup BackupConfig
	Auth   AuthConfig `validate:"ignore"` // validated by AuthConfig.Validate, see below
	TLS    TLSConfig  `validate:"ignore"` // validated by Config.Validate, see below
}

// DocumentSizeLimit returns the largest object document, in bytes, that the server
// accepts in a request body: MaxDocumentSize, or DefaultMaxDocumentSize if it is not
// set (for example, in a Config that is constructed directly).
func (c Config) DocumentSizeLimit() int64 {
	if c.MaxDocumentSize == 0 {
		return DefaultMaxDocumentSize
	}
	return c.MaxDocumentSize
}

func New() (conf *Config, err error) {
	conf = new(Config)
	if err = confire.Process(Prefix, conf); err != nil {
		return nil, err
	}
	return conf, nil
}

// Custom validations are added here, particularly validations that require one or more
// fields to be processed before the validation occurs.
//
// The PID and region identify the versions that the local replica writes, so they are
// checked here as well as by the required tags: a Config that is constructed directly
// rather than loaded from the environment is only checked by Validate.
//
// TLSConfig.Validate is called here rather than by confire on the nested field,
// because confire v1.2.0 calls Validate on a nested struct twice (once for the struct
// and once for the field), which reports each error twice and loads the certificate
// chain twice. The TLS and Auth fields are tagged validate:"ignore" so that confire
// skips them; they are validated by their own Validate methods, called here.
// TODO(sc-42057): remove the tag and this call once confire is fixed.
func (c Config) Validate() (err error) {
	if c.PID == 0 {
		err = confire.Join(err, confire.Invalid("", "pid", "must not be 0, which is reserved for system versions"))
	}

	if c.Region == region.UNKNOWN {
		err = confire.Join(err, confire.Invalid("", "region", "must be a known region other than UNKNOWN"))
	}

	if c.MaxDocumentSize < 0 {
		err = confire.Join(err, confire.Invalid("", "maxDocumentSize", "must not be negative"))
	}

	if c.Store.InitialMmapSize < 0 {
		err = confire.Join(err, confire.Invalid("store", "initialMmapSize", "must not be negative"))
	}

	if c.Backup.Timeout < 0 {
		err = confire.Join(err, confire.Invalid("backup", "timeout", "must not be negative"))
	}

	for _, address := range c.GetAdvertiseAddr() {
		if _, aerr := metadata.CanonicalAddress(address); aerr != nil {
			err = confire.Join(err, confire.Wrap("", "advertiseAddr", "%q is not valid: %s", aerr, address, aerr))
		}
	}

	// Invalid peers of the list are skipped rather than stopping the replica, so only a
	// list that cannot be read is a configuration error.
	var invalid errors.ValidationErrors
	if _, perr := c.LoadBootstrapPeers(); perr != nil && !errors.As(perr, &invalid) {
		err = confire.Join(err, confire.Wrap("", "bootstrapPeers", "could not read the list of peers in %s: %s", perr, c.BootstrapPeers, perr))
	}

	if aerr := c.Auth.Validate(); aerr != nil {
		err = confire.Join(err, aerr)
	}

	if terr := c.TLS.Validate(); terr != nil {
		err = confire.Join(err, terr)
	}

	return err
}
