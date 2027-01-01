---
title: Indexes and Queries
weight: 3
aliases:
  - /client/indexes/
---

An index finds the objects of a collection by the value of a field of their documents. The Go client creates and manages indexes, and queries them for the objects that match a value, a prefix, or a range. The replica computes the index entries from the documents it stores, so the client only stores documents. How indexes work on the replica is described in [Indexes](/architecture/storage/indexes/).

The examples on this page use a `turtles` collection of JSON documents such as:

```json
{"tag": "leatherback", "length": 180, "seen": "2026-12-16T00:00:00Z"}
```

## Managing indexes

Create an index with a name, a type, and the field it is computed from. The replica derives the index ID from the collection ID and the name, and fills the index from the objects the collection already holds:

```go
tag, err := cli.CreateIndex(ctx, "turtles", &metadata.Index{
	Name:  "tag",
	Type:  metadata.UNIQUE,
	Field: &metadata.Field{Name: "tag", Type: metadata.StringField},
})
```

If an object cannot be indexed, such as two turtles with the same tag in a UNIQUE index, `CreateIndex` returns the replica's error (409 for a duplicate value) and the index is not created. Creating an index on a large collection holds the database's write transaction until it is filled, so writes to the database wait for it.

Every method names the collection and the index by their IDs or their names:

| Method | Action |
| ------ | ------ |
| `ListIndexes(ctx, collection)` | Lists the indexes of the collection. |
| `CreateIndex(ctx, collection, index)` | Creates an index and fills it from the stored objects. |
| `RetrieveIndex(ctx, collection, index)` | Retrieves an index. |
| `UpdateIndex(ctx, collection, index)` | Checks an update; the ID, name, type, field, and ref of an index cannot be changed. |
| `DeleteIndex(ctx, collection, index)` | Drops an index and its entries. |
| `Reindex(ctx, collection, index)` | Rebuilds an index from the stored documents, or every index of the collection if `index` is empty. Use it to repair lost entries. |

## Queries

`QueryIndex` returns an iterator over the objects that match an `IndexQuery`, in index order: by value, then by object ID for objects that share a value. Set one kind of match:

| Field | Yields the objects whose field |
| ----- | ------------------------------ |
| `Value` | equals the value |
| `Prefix` | starts with the prefix; STRING and BLOB fields only |
| `Start`, `End` | is at least `Start` and less than `End`; leave either nil to leave that end open |

A nil query yields every object in the index. Set `NoData` to receive the metadata of each object without its document.

Values are Go values of the field's type: `string`, `[]byte`, `ulid.ULID`, `uuid.UUID`, `int64`, `uint64`, `float64`, `time.Time`, or `bool`. A value of another type, such as an untyped integer constant that Go makes an `int`, is rejected before the request is sent, so write `int64(95)` rather than `95`.

For example, every turtle seen during the week of 14 December 2026, assuming an index named `seen` on a TIME field:

```go
query := &client.IndexQuery{
	Start: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
	End:   time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC),
}

for obj, err := range cli.QueryIndex(ctx, "turtles", "seen", query) {
	if err != nil {
		return err
	}
	fmt.Println(obj.Metadata.ObjectID, string(obj.Data))
}
```

The replica streams the objects as the loop reads them. Breaking out of the loop closes the stream, so the replica stops sending it. The iteration ends with an error if the query is rejected, such as a 400 for a value that cannot be used with the index or a 404 for an unknown index, or if the stream is cut off, so that a partial result is never mistaken for a complete one.

To find the one object with a value of a UNIQUE index, use `LookupUnique`, which returns a 404 error (`errors.ErrNotFound`) if no object has the value:

```go
obj, err := cli.LookupUnique(ctx, "turtles", "tag", "leatherback")
```
