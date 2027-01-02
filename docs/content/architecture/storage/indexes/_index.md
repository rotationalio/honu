---
title: Indexes
weight: 50
---

An index finds the objects in a collection by the value of a field, such as every turtle sighted in a country, without reading every object. Indexes are defined when the collection is created or added to it later (see [Managing indexes](#managing-indexes)), and the server keeps them up to date: clients store documents and never send index values.

Each index has a name, a type, and a field. The field is a dot path into the document, such as `sightings.country`, and a field type that says how its values are compared. Two index types are supported:

- **UNIQUE** maps each value to one object. Storing a second object with a value that another object already has is rejected.
- **INDEX** maps each value to every object that has it. Use it for values that many objects share, such as a country code.

Index names follow the same rules as collection names and are case-insensitive: an index created as `Country` is stored as `country`, and requests for `Country` or `COUNTRY` find it (see [names](/architecture/databases/#names)). The ID of an index is derived from the collection ID and the canonical index name, in the same way as collection IDs are derived from names, so replicas that create the same index agree on its ID.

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

### System collections

The server keeps one index of its own, on the usernames in the `users` collection of the [system database](/architecture/databases/#the-system-database) (see [Users](/architecture/auth/#users)). The records in that collection are lani-encoded rather than JSON or msgpack, so the server computes their entries from the fields of the record. Clients cannot change or drop the index, because the API does not serve the system database.

### Rejected writes

The server checks every index before it changes anything, so a rejected write stores nothing and leaves every index as it was. The reply names the index that rejected the write.

| Status | Reason |
| ------ | ------ |
| 409 Conflict | Another object already has the value of a UNIQUE index. |
| 415 Unsupported Media Type | The document is not JSON or msgpack. |
| 422 Unprocessable Entity | The document cannot be parsed, or a value of the field cannot be converted to the field type, such as a string in an INT field. |

### Managing indexes

An index can be added to or dropped from a collection at any time; the Go client's methods for these routes are described in [Indexes and Queries](/user-guide/go/indexes/). Each route names the database by its name, and the collection and the index by their IDs or their names (see [Databases](/architecture/databases/#routes) for the routes of every resource):

| Route | Action | Reply |
| ----- | ------ | ----- |
| `GET /v1/db/{db}/clct/{clct}/idx` | List the indexes of the collection | 200 with the indexes |
| `POST /v1/db/{db}/clct/{clct}/idx` | Create an index and fill it from the stored objects | 201 with the index |
| `GET /v1/db/{db}/clct/{clct}/idx/{idx}` | Retrieve an index | 200 with the index |
| `PUT /v1/db/{db}/clct/{clct}/idx/{idx}` | Check an update to an index | 200 with the index |
| `DELETE /v1/db/{db}/clct/{clct}/idx/{idx}` | Drop an index | 204 |
| `POST /v1/db/{db}/clct/{clct}/idx/{idx}/reindex` | Rebuild an index | 204 |
| `POST /v1/db/{db}/clct/{clct}/idx/reindex` | Rebuild every index of the collection | 204 |

**Create.** The request body is the index without an ID, since the server derives it from the collection ID and the name. For example, to find turtles by the country they were sighted in:

```json
{"name": "country", "type": "INDEX", "field": {"name": "sightings.country", "type": "STRING"}}
```

Creating an index writes a new version of the collection metadata and backfills the index: it computes the entries of the latest live version of every object in the collection. If any object cannot be indexed, the index is not created and nothing of it remains. The reply names the index and the object, with the status of a [rejected write](#rejected-writes): 409 if two objects have the same value of a UNIQUE index, 415 if a document is not JSON or msgpack, or 422 if a value cannot be converted to the field type.

The backfill runs in the database's single write transaction, so writes to every collection of the database wait until it finishes. On a large collection this can take a while; in v1 that is accepted, so create indexes on large collections when writes can wait. Like a query, the backfill first reads the ID of every object into memory, 16 bytes each, and then indexes the objects one at a time.

**Update.** The ID, name, type, field, and ref of an index cannot be changed, and an index has no other attributes, so an update changes nothing. It replies with the stored index if the body matches it, and with 400 Bad Request listing each attribute that differs otherwise. Attributes left out of the body are not compared. To change an index, drop it and create a new one.

**Drop.** Dropping an index writes a new version of the collection metadata without the index and deletes its entries. Later writes no longer maintain it, and a new index can be created with its name.

**Reindex.** Rebuilding an index empties it and backfills it again from the stored documents, without changing the collection metadata. It is for repair, such as an index whose entries were lost, and it holds the write transaction for as long as a backfill does.

Index changes are made on the replica that receives the request. Replicating them to other replicas is not built yet.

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
GET /v1/db/{db}/clct/{clct}/idx/{idx}/obj
```

The query parameters choose one kind of match. A query without a match streams every object in the index.

| Parameters | Streams the objects whose field |
| ---------- | ------------------------------- |
| `value=V` | is `V` |
| `prefix=P` | starts with `P`; STRING and BLOB fields only |
| `start=S&end=E` | is at least `S` and less than `E`; leave either out to leave that end open |

Values are written as text in the form of the field type: the string itself, standard base64 for BLOB, canonical strings for ULID and UUID, decimal numbers for INT, UINT, and FLOAT, RFC 3339 for TIME, and `true` or `false` for BOOL. Percent-encode characters that are not allowed in a query string, such as the `+` of a base64 value or a time zone offset.

For example, every turtle in the `reef` database sighted in Mexico, and every turtle seen during the week of 14 December 2026:

```text
GET /v1/db/reef/clct/turtles/idx/country/obj?value=MX
GET /v1/db/reef/clct/turtles/idx/seen/obj?start=2026-12-14T00:00:00Z&end=2026-12-21T00:00:00Z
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
