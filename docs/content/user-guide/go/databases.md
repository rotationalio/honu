---
title: Databases
weight: 1
---

The Go client manages databases with these methods, whether or not its DSN names a database. Names are matched without regard to case, and the system database `honu` cannot be listed, created, retrieved, or dropped.

| Method | Does |
| ------ | ---- |
| `ListDatabases(ctx)` | Lists the databases on the replica. |
| `CreateDatabase(ctx, db)` | Creates a database with no collections; 409 if the name is in use. |
| `RetrieveDatabase(ctx, name, opts...)` | Retrieves the metadata of a database, optionally only if it has changed (see [Conditional retrieves](/user-guide/go/objects/#conditional-retrieves)). |
| `DropDatabase(ctx, name)` | Drops a database and all of its collections. |

For example, a client without a database creates the `reef` database, and a second client works in it:

```go
admin, err := client.New("honu://honu.example.com?tlsmode=verify")
if _, err = admin.CreateDatabase(ctx, &metadata.Database{Name: "reef"}); err != nil {
	return err
}

reef, err := client.New("honu://honu.example.com/reef?tlsmode=verify")
turtles, err := reef.CreateCollection(ctx, &metadata.Collection{Name: "turtles"})
```
