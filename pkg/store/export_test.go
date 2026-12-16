package store

// OpenNames returns the names of the databases whose stores the registry holds open, so
// that tests can check the registry without reaching its internals.
func (dbs *Databases) OpenNames() []string {
	dbs.RLock()
	defer dbs.RUnlock()

	names := make([]string, 0, len(dbs.stores))
	for name := range dbs.stores {
		names = append(names, name)
	}
	return names
}
