---
title: Objects
weight: 2
---

## Conditional retrieves

A retrieve of a database, collection, object, metadata, or version can be conditional. The client sends the version it already holds in the `If-None-Match` request header, and the replica replies 304 Not Modified, with no body, if the item has not changed since that version.

The header takes one of these values:

- `*`, which matches any item that exists.
- One or more entity tags, separated by commas. An entity tag is a version in double quotes, such as `"8.12"`. A weak tag, `W/"8.12"`, matches the same version.

A malformed header is ignored, and the replica returns the item as it would without the header. A missing item still returns its error, such as 404, whatever the header says. See [Conditional requests](/architecture/api/#conditional-requests) for how the replica compares the versions.

The Go client sets the header with the `client.IfNoneMatch` option, which the retrieve methods for databases, collections, objects, metadata, and versions accept. Pass the version you already hold as a `lamport.Scalar` (or a pointer to one), such as `db.Version.Scalar`, or as a string in the form `PID.VID`, such as `"8.12"`. The client adds the quotes, so do not quote the string yourself. A string that is not in that form, including one that is already quoted, returns `client.ErrInvalidETag` before the request is sent. Pass `"*"` to match any item that exists. Several versions can be given in one option, and several options are combined.

When the item has not changed, the client returns a nil value and `client.ErrNotModified`, so you keep the copy you have:

```go
// reefVersion is the lamport.Scalar of a version that an earlier retrieve returned.
meta, err := cli.RetrieveDatabase(ctx, "reef", client.IfNoneMatch(reefVersion))
if errors.Is(err, client.ErrNotModified) {
	// The database has not changed since reefVersion; keep the metadata you have.
}
```
