package config

// StoreConfig configures where and how the replica stores its databases.
//
// DataDir is set by the HONU_DATA_DIR environment variable. Each database is stored in
// its own directory inside it, named by the canonical name of the database, and the
// system database is stored in the honu directory. The directory is created if it does
// not exist.
//
// InitialMmapSize is the size of the memory map that each database is opened with. A
// write that grows a database beyond its map waits for the reads of the database, such
// as the copy of a backup, and new reads wait for it; a map that is larger than the
// database avoids this. It reserves address space rather than memory.
type StoreConfig struct {
	ReadOnly bool   `default:"false" split_words:"false" desc:"open the underlying data store in read-only mode"`
	DataDir  string `required:"true" env:"HONU_DATA_DIR" desc:"path to the directory that holds the databases, which is created if missing"`

	InitialMmapSize int `split_words:"true" default:"0" desc:"bytes of memory map to open each database with, so that writes do not wait for a backup until a database outgrows it"`
}
