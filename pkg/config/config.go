package config

import (
	"time"

	"go.rtnl.ai/confire"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/x/region"
)

// All environment variables will have this prefix unless otherwise defined in struct
// tags. For example, the conf.BindAddr environment variable will be HONU_BIND_ADDR
// because of this prefix and the split_words struct tag in the conf below.
const Prefix = "honu"

// Config contains all of the configuration parameters for an honudb instance and is
// loaded from the environment or a configuration file with reasonable defaults for
// values that are omitted. The Config should be validated in preparation for running
// the honudb instance to ensure that all server operations work as expected.
type Config struct {
	// The logger config is embedded (rather than a named field) so that confire uses
	// the honu prefix for its environment variables, e.g. HONU_LOG_LEVEL.
	logger.Config
	PID          uint32        `required:"true" desc:"the unique process id for this replica (must not be 0)"`
	Region       region.Region `required:"true" desc:"the region this replica runs in, by name (e.g. gcp-us-east-1b) or code"`
	Maintenance  bool          `default:"false" desc:"if true, the replica will start in maintenance mode"`
	BindAddr     string        `split_words:"true" default:":3264" desc:"the ip address and port to bind the honu database server on"`
	ReadTimeout  time.Duration `split_words:"true" default:"20s" desc:"amount of time allowed to read request headers before server decides the request is too slow"`
	WriteTimeout time.Duration `split_words:"true" default:"20s" desc:"maximum amount of time before timing out a write to a response"`
	IdleTimeout  time.Duration `split_words:"true" default:"10m" desc:"maximum amount of time to wait for the next request while keep alives are enabled"`
	Store        StoreConfig
}

type StoreConfig struct {
	ReadOnly bool   `default:"false" split_words:"false" desc:"open the underlying data store in read-only mode"`
	DataPath string `required:"true" split_words:"true" desc:"path to the database file, which is created if missing; its directory must already exist"`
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
// The PID and region identify the versions that this replica writes, so they are
// checked here as well as by the required tags: a Config that is constructed directly
// rather than loaded from the environment is only checked by Validate.
func (c Config) Validate() (err error) {
	if c.PID == 0 {
		err = confire.Join(err, confire.Invalid("", "pid", "must not be 0, which is reserved for system versions"))
	}

	if c.Region == region.UNKNOWN {
		err = confire.Join(err, confire.Invalid("", "region", "must be a known region other than UNKNOWN"))
	}

	return err
}
