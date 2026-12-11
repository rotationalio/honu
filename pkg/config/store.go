package config

type StoreConfig struct {
	ReadOnly bool   `default:"false" split_words:"false" desc:"open the underlying data store in read-only mode"`
	DataPath string `required:"true" split_words:"true" desc:"path to the database file, which is created if missing; its directory must already exist"`
}
