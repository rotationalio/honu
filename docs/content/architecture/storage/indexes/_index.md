---
title: Indexes
weight: 50
---

An index finds the objects in a collection by the value of a field, such as every turtle sighted in a country, without reading every object. Indexes are defined when the collection is created, and the server keeps them up to date: clients store documents and never send index values.

Each index has a name, a type, and a field. The field is a dot path into the document, such as `sightings.country`, and a field type that says how its values are compared. Two index types are supported:

- **UNIQUE** maps each value to one object. Storing a second object with a value that another object already has is rejected.
- **INDEX** maps each value to every object that has it. Use it for values that many objects share, such as a country code.

The ID of an index is derived from the collection ID and the index name, in the same way as collection IDs are derived from names, so replicas that create the same collection agree on the IDs of its indexes.

### Computing entries

The server computes the entries of every index from the document in the same transaction as each write, so the indexes always match the latest version of each object. Only JSON and msgpack documents can be stored in a collection with indexes.

- **Sparse.** A document that does not have the field, or whose field is null, has no entry.
- **Arrays.** An array anywhere along the path adds one entry for each element. In `{"sightings": [{"country": "US"}, {"country": "MX"}]}`, the field `sightings.country` has the values `US` and `MX`.
- **Latest live version only.** An update replaces the entries of the previous version, and a delete or destroy removes the object's entries. Restoring or recreating an object adds the entries of its new version.
- **Not replicated.** Each replica builds its entries from the documents it holds.

JSON has no types for IDs, times, or bytes, so these values are strings in JSON documents. Msgpack documents can use msgpack's own types instead:

| Field type | JSON value | Msgpack value |
| ---------- | ---------- | ------------- |
| STRING | string | string |
| BLOB | base64 string | bin, or a base64 string |
| ULID, UUID | canonical string | 16 bytes of bin, or a canonical string |
| INT, UINT | a whole number in range | integer in range |
| FLOAT | any number | any number |
| TIME | RFC 3339 string | timestamp extension, or an RFC 3339 string |
| BOOL | `true` or `false` | bool |

### Rejected writes

The server checks every index before it changes anything, so a rejected write stores nothing and leaves every index as it was. The reply names the index that rejected the write.

| Status | Reason |
| ------ | ------ |
| 409 Conflict | Another object already has the value of a UNIQUE index. |
| 415 Unsupported Media Type | The document is not JSON or msgpack. |
| 422 Unprocessable Entity | The document cannot be parsed, or a value of the field cannot be converted to the field type, such as a string in an INT field. |

### Layout and lookups

Each index is a bucket nested in the collection's bucket, named by the index ID. Its keys encode values so that they sort in the same order as the values: negative numbers before positive ones, earlier times before later ones, and strings in byte order.

- A **UNIQUE** entry maps the value's key to the object ID.
- An **INDEX** entry maps the value's key followed by the object ID to the object ID, so objects that share a value are stored next to each other, in object ID order.

Because the keys sort in value order, an index supports three kinds of lookup, each returning object IDs in value order:

- **Exact:** the objects with a value.
- **Prefix:** the objects whose STRING or BLOB value starts with a prefix.
- **Range:** the objects whose value is at least a start value and less than an end value. Either end can be left open.

### Queries

A query streams the objects that match a value of one index, in index order: by value, then by object ID for objects that share a value. The index is named by its ID or its name:

```text
GET /v1/collections/{collectionID}/indexes/{indexID}/objects
```

The query parameters choose one kind of match. A query without a match streams every object in the index.

| Parameters | Streams the objects whose field |
| ---------- | ------------------------------- |
| `value=V` | is `V` |
| `prefix=P` | starts with `P`; STRING and BLOB fields only |
| `start=S&end=E` | is at least `S` and less than `E`; leave either out to leave that end open |

Values are written as text in the form of the field type: the string itself, standard base64 for BLOB, canonical strings for ULID and UUID, decimal numbers for INT, UINT, and FLOAT, RFC 3339 for TIME, and `true` or `false` for BOOL. Percent-encode characters that are not allowed in a query string, such as the `+` of a base64 value or a time zone offset.

For example, every turtle sighted in Mexico, and every turtle seen during the week of 14 December 2026:

```text
GET /v1/collections/turtles/indexes/country/objects?value=MX
GET /v1/collections/turtles/indexes/seen/objects?start=2026-12-14T00:00:00Z&end=2026-12-21T00:00:00Z
```

The reply is a stream in the same format as the objects list: lani frames for `application/honu+lani`, or newline-delimited JSON, ending with a status frame that counts the objects. Add `data=false` to stream the metadata of each object without its document.

The query reads the index and the objects in one read transaction, so it never streams a deleted object. To combine several indexes, run a query on each and intersect the results.

A query runs in two passes. First it reads the ID of every matching object from the index into memory. Then it streams the objects, reading each one from the collection by its ID. Reading the IDs first means that the query never moves through the index bucket and the collection bucket at the same time. Each ID is 16 bytes, so the IDs take little memory even for large results: a query that matches 100,000 objects holds 1.6 MB of IDs while it streams them.

| Status | Reason |
| ------ | ------ |
| 400 Bad Request | A value cannot be parsed as the field type, the query sets more than one kind of match, a prefix is used on a field that is not STRING or BLOB, or `data` is not `true` or `false`. |
| 404 Not Found | The collection or the index does not exist. |
| 406 Not Acceptable | The `Accept` header allows neither lani nor JSON streams. |

These errors are replies sent before the stream starts. A query that sets more than one kind of match, or a `data` value that is not `true` or `false`, lists the parameters in the reply's `errors` (see [Error Replies](/architecture/errors/#invalid-requests)); the other 400 replies name the index.
