package config

// StoreConfig configures where and how the replica stores its databases.
//
// DataDir is set by the HONU_DATA_DIR environment variable. Each database is stored in
// its own directory inside it, named by the canonical name of the database, and the
// system database is stored in the honu directory. The directory is created if it does
// not exist.
type StoreConfig struct {
	ReadOnly bool   `default:"false" split_words:"false" desc:"open the underlying data store in read-only mode"`
	DataDir  string `required:"true" env:"HONU_DATA_DIR" desc:"path to the directory that holds the databases, which is created if missing"`
}
