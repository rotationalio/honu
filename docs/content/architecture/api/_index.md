---
title: API
weight: 25
---

The Honu API is an HTTP/2 text and binary API. Each request names a resource with its route, uses the method to say what to do with it, and negotiates its body format with the headers. The API serves three body formats: JSON, msgpack, and [lani](/architecture/lani/), Honu's own binary encoding. The [databases](/architecture/databases/) page describes what the databases, collections, objects, and versions are; this page describes how the server exposes them.

## Routes

Every route for data starts with `/v1/db/{db}`, and each resource has a short name in the route. The routes nest in the same order as the resources: databases hold collections, collections hold objects and indexes, and objects hold versions.

| Resource | Managed at | Accessed at |
|---|---|---|
| Databases | `/v1/db` | `/v1/db/{db}` |
| Collections | `/v1/db/{db}/clct` | `/v1/db/{db}/clct/{clct}` |
| Objects | `/v1/db/{db}/clct/{clct}/obj` | `/v1/db/{db}/clct/{clct}/obj/{obj}` |
| Versions | `/v1/db/{db}/clct/{clct}/obj/{obj}/ver` | `/v1/db/{db}/clct/{clct}/obj/{obj}/ver/{ver}` |
| Indexes | `/v1/db/{db}/clct/{clct}/idx` | `/v1/db/{db}/clct/{clct}/idx/{idx}` |

A route that manages a resource is the collection of its items: `GET` lists them and `POST` creates one. A route that accesses one item uses the same path with the item's name or ID in it: `GET` retrieves it, `PUT` updates it, and `DELETE` deletes it.

The path parameters identify the items:

- `{db}` is a database name, matched without regard to case (see [names](/architecture/databases/#names)).
- `{clct}` is a collection's name or ID.
- `{obj}` is an object's ID, a ULID.
- `{ver}` is a version, written as `PID.VID`, such as `8.12`. It is the version of the object, and the same form as an ETag without its quotes.
- `{idx}` is an index's name or ID.

Names are escaped in the path, so a name with a character that is special in a URL, such as a space, is percent-encoded.

Actions and views keep their full names after the resource they act on:

| Route | Does |
|---|---|
| `GET .../clct/{clct}/count` | Count the live objects in the collection |
| `GET .../obj/{obj}/meta` | Retrieve the metadata of the latest version of the object |
| `GET .../obj/{obj}/ver` | Stream every version of the object, from the newest |
| `POST .../obj/{obj}/ver` | Restore an earlier version, by writing a new version with its document |
| `GET .../obj/{obj}/ver/{ver}` | Retrieve one version of the object, including a tombstone |
| `GET .../obj/{obj}/ver/{ver}/meta` | Retrieve the metadata of one version |
| `POST .../idx/reindex` | Rebuild every index of the collection |
| `POST .../idx/{idx}/reindex` | Rebuild one index |
| `GET .../idx/{idx}/obj` | Stream the objects that match the query, such as a value or a range |

The status route, `/v1/status`, the [backup](#backups) route, `/v1/backup`, the [peer](#peers) routes, `/v1/peers`, the [user](#users) routes, `/v1/users`, and the health probes, `/healthz`, `/livez`, and `/readyz`, belong to the replica rather than to a database, and stay outside `/v1/db`.

Because the database is always the component after `/v1/db`, no database name can be mistaken for another route, and the router can register every pattern without conflicts.

### Unmatched requests

A request for a path that matches no route receives a 404. A request for a known path with a method that the path does not support receives a 405 with an `Allow` header that lists the methods it does support. Both replies are rendered in the negotiated format (see [Content negotiation](#content-negotiation)).

A path with a trailing slash is redirected to the same path without it: `GET` and `HEAD` receive a 301, and other methods a 308.

## Operations

Every resource supports the operations below, unless its table notes otherwise. The status codes are those of a successful request; the [error replies](/architecture/errors/) page describes the rest.

| Resource | List (`GET`) | Create (`POST`) | Retrieve (`GET`) | Update (`PUT`) | Delete (`DELETE`) |
|---|---|---|---|---|---|
| Databases | 200, all databases except `honu` | 201 with the database | 200 | Not yet | 204, and every collection in it is dropped |
| Collections | 200 | 201 with the collection | 200 | 200 with the collection | 204, and its objects and indexes are dropped |
| Objects | 200, streamed | 201 with the metadata and a `Location` | 200 with the document | 200 with the new version's metadata | 204, which leaves a tombstone |
| Versions | 200, streamed | Restore, see below | 200 with the document | Not supported | Not supported |
| Indexes | 200 | 201 with the index | 200 | 200 with the index | 204 |

Several points cover the table:

- **Objects** are created with `POST` to the collection of objects. The client may choose the ID with the `Honu-Object-ID` header; otherwise the server assigns one. Updating an object writes a new version of it. An update may carry an `If-Match` header with the ETag of the latest version, which makes it conditional: it returns 412 if the latest version is not that version.
- **Deleting** an object writes a tombstone as its latest version, so that the deletion replicates. A `Honu-Destroy: true` header on the delete removes the object's version history instead and leaves a destroy marker. Requests for a deleted object return 410.
- **Restoring** a version of an object is a `POST` to its versions. The reply is 201 with the new version and its `Location`, or 200 if the version is already the latest, in which case nothing is written. A tombstone cannot be restored, and the reply is 400.
- **Lists** of databases, collections, and indexes are one reply in the negotiated format. Lists of objects, versions, and index matches are streams, described in [Streams](#streams).
- **Counting** the objects of a collection is an action, not a list: `GET .../count` replies with the number as the body. The `HEAD` request for a collection's route also reports the count, in the `Honu-Count` header.

Every `GET` route also answers `HEAD` with the same headers and no body.

### Query parameters

The list and query routes for objects and indexes accept parameters in the query string:

| Route | Parameters |
|---|---|
| Objects | `start`, an object ID to begin the list at; `tombstones=true`, to include deleted objects; `destroyed=true`, to include destroyed objects, which also includes deleted ones |
| Index objects | The field's value, or a `prefix`, or a `start` and `end` range, depending on the index; `data=false`, to stream the objects without their documents |

A malformed parameter returns 400 before the stream starts.

## Content negotiation

A request and its reply each have a format, and the headers choose it. A request states its format in its `Content-Type` header, and asks for the reply's format in `Accept`.

### Request bodies

The `Content-Type` of a request with a body selects how the server decodes it:

| `Content-Type` | Decoded as |
|---|---|
| `application/json` | JSON |
| `application/msgpack` | msgpack |
| `application/honu+lani` | lani |

The [msgpack](/architecture/msgpack/) and [lani](/architecture/lani/) pages describe how each type is encoded.

A request with a missing or unsupported `Content-Type` is rejected with 415. A body that is not a document is limited to 10 MiB.

An object's document is different: its body is any bytes, and its `Content-Type` is stored as the object's MIME type. A document request without a valid `Content-Type` is rejected with 415. The MIME type is what the document is served as later, so it should be the document's real type, such as `text/plain` or `application/json`.

### Reply bodies

The server replies in the first type in the client's `Accept` header that it can write. The values are separated by commas, and parameters such as quality values are ignored, so the order of the list is what counts. The types are:

- `application/honu+lani`, the lani encoding.
- `application/msgpack`.
- `application/json`, which `*/*` and a missing `Accept` header also select.

If no type in the header is one the server can write, the reply is 406 Not Acceptable, in JSON. The client's format is also its default: the Go client sends the format it was created with, and decodes the reply by its `Content-Type`.

Most replies are written in the negotiated format. Two are not:

- **Documents.** A request for an object's document, `GET .../obj/{obj}` or a version of it, replies with the document itself, in the document's stored `Content-Type`. Only a client that accepts `application/honu+lani` gets a lani frame instead, with the object's metadata and its document together. The document is never converted to JSON or msgpack.
- **Streams.** The stream formats are described next.

### Streams

Lists of objects and versions, and query results for indexes, are streamed as one item at a time. The stream format is negotiated from `Accept`:

- `application/honu+lani` streams lani frames. Each frame is a one byte kind followed by a lani frame: an object, with its metadata and document, or the status of the stream.
- `application/json`, `*/*`, or a missing `Accept` header streams newline-delimited JSON. Each line is an object, with its document in base64, or the status.
- Any other type, including msgpack, receives 406 before the stream starts.

Every stream ends with one status frame. Its code is 200 if every object was sent, or the status of the error that ended the stream early. A client can therefore tell a complete stream from one that was cut short.

### Authentication

Every route except the status route, the health probes, and the authenticate routes requires an `Authorization: Bearer` header with a token. A request without a valid token receives 401, and a token for the wrong database or the wrong audience receives 403. The [authentication](/architecture/auth/) page describes the tokens, the audiences, and the authenticate routes.

### Errors

An error reply has the status code of the failure and a body that holds the reply's `error` field, in the negotiated format. A client that accepts none of the formats receives the message as plain text. The [error replies](/architecture/errors/) page describes the reply's fields and the status codes.

## Peers

The peer routes manage the [list of peers](/deployment/peers/) of the replica, for an administrator. Replicas do not use them to talk to each other. They need a management token.

| Route | Does | Success |
|---|---|---|
| `GET /v1/peers` | List the peers in PID order, including the replica itself | 200 |
| `POST /v1/peers` | Add a peer | 201 with the peer |
| `GET /v1/peers/{pid}` | Retrieve a peer | 200 with the peer |
| `PUT /v1/peers/{pid}` | Replace a peer; fields left out of the body are cleared | 200 with the peer |
| `DELETE /v1/peers/{pid}` | Delete a peer, which leaves a tombstone | 204 |

The other replies are:

| Status | Reason |
|---|---|
| 400 | The peer is not valid, such as an address that cannot be parsed, or the body of a `PUT` names another PID |
| 404 | The peer does not exist or has been deleted |
| 409 | The PID exists, or the request would create, change, or delete the entry of the replica that serves it |
| 422 | A change to the peers of a read-only replica |

A retrieve, create, or update replies with the peer's `ETag`, and a retrieve supports [conditional requests](#conditional-requests). `PUT` does not check `If-Match`, so the last write wins.

## Users

The user routes manage the [users](/architecture/auth/#users) who can authenticate with the replica. They need a management token. In a path, `{user}` is a user's ID or username.

| Route | Does | Success |
|---|---|---|
| `GET /v1/users` | List the users in ID order | 200 |
| `POST /v1/users` | Create a user from a `username` and `password` | 201 with the user |
| `GET /v1/users/{user}` | Retrieve a user | 200 with the user |
| `DELETE /v1/users/{user}` | Delete a user, which leaves a tombstone | 204 |
| `PUT /v1/users/{user}/password` | Set a new `password`; the current one is not asked for | 200 with the user |

A user in a reply has its `id`, `username`, `created`, and `modified` fields, and never a password or its hash. The other replies are:

| Status | Reason |
|---|---|
| 400 | The username or password is not valid; the reply lists every invalid field |
| 404 | The user does not exist or has been deleted |
| 409 | The username is taken, or the request would delete the last user |
| 422 | A change to the users of a read-only replica |
| 503 | The replica is too busy hashing other passwords |

A retrieve, create, or password change replies with the user's `ETag`, and a retrieve supports [conditional requests](#conditional-requests).

## Backups

`GET /v1/backup` streams a backup of the replica while it keeps serving requests. The reply is a gzipped tar archive (`application/gzip`) that `honudb restore` reads. It needs a management token.

| Parameter | Values | Selects |
|---|---|---|
| `db` | A database name | Only that database. By default the backup holds every database, including `honu` |
| `history` | `full` (default) | Every version |
| | `none` | Only the latest version of each object and record, including tombstones |
| | `restart` | The latest versions rewritten as version 1, without deleted records. Do not restore such a backup into a cluster that holds the original data |

A backup holds no signing keys that can sign: a restored replica creates a new one. It does hold users and their password hashes, so store it as carefully as the data directory.

Only one backup runs at a time, until every caller has downloaded it. A request with the same parameters shares the running backup, unless `HONU_BACKUP_REJECT_CONCURRENT` is true. The other replies are:

| Status | Reason |
|---|---|
| 400 | `history` has another value |
| 404 | The database in `db` does not exist |
| 429 | A backup is running that this request cannot share |
| 503 | The databases were not copied within `HONU_BACKUP_TIMEOUT` |

If a backup fails after the archive has started, including when it reaches the timeout, the server aborts the response, so the download fails rather than ending early. A client that stops reading for longer than `HONU_WRITE_TIMEOUT` is cut off in the same way.

## Headers

The server reads these request headers:

| Header | Used by |
|---|---|
| `Accept` | The format of the reply, and the format of a stream (see [Content negotiation](#content-negotiation)) |
| `Content-Type` | The format of a request body, and the MIME type of an object's document |
| `If-None-Match` | Conditional retrieves, which reply 304 when the tag matches (see [Conditional requests](#conditional-requests)) |
| `If-Match` | Object updates, which are conditional on the ETag of the latest version |
| `X-Request-ID` | The request ID, which the server uses if it is valid and otherwise replaces with a new one |
| `Honu-Object-ID` | Creating an object with a chosen ID |
| `Honu-Destroy` | Deleting an object: `true` destroys its history, and `false` or no header deletes it |
| `Honu-Schema` | The schema of the document, as `name@major.minor.patch`, on create and update |
| `Honu-Owner`, `Honu-Group` | The owner and group of the object, as ULIDs, on create and update |

On create and update, a schema, owner, or group header sets that field of the new version. On update, a field whose header is not sent keeps its value from the latest version.

The server writes these response headers:

| Header | Sent with |
|---|---|
| `Content-Type` | Every reply with a body. For a document, the stored MIME type, or lani for a lani frame |
| `Content-Length` | Documents and lani frames |
| `ETag` | Databases, peers, users, collections, objects, metadata, and versions: the version in quotes, such as `"8.12"` |
| `Last-Modified` | Objects, metadata, and versions |
| `Location` | Creating an object, and restoring a version: the path of the new item |
| `Allow` | A 405 reply |
| `Honu-Object-ID` | Objects and versions: the object's ID |
| `Honu-Created` | Objects: when the object was created, in RFC 3339 format |
| `Honu-Schema`, `Honu-Owner`, `Honu-Group` | Objects, when the metadata sets them |
| `Honu-Count` | A `HEAD` request for a collection: the number of live objects |
| `X-Request-ID` | Every reply, including redirects, maintenance replies, and 404 and 405 replies |
| `X-Content-Type-Options: nosniff` | Error replies |

The Go client also sends an `Accept-Language` header. The server does not read it yet.

## Maintenance mode

When the replica is in maintenance mode, every request receives a 503 with a status reply in the negotiated format. The health probes, `/healthz`, `/livez`, and `/readyz`, still answer, so that the replica is not restarted while it is in maintenance.

## Conditional requests

A route that retrieves one database, peer, user, collection, object, or version replies with an `ETag` header: the version of the item in double quotes, such as `"8.12"`. A client that already holds a version sends that ETag in `If-None-Match` to find out whether the item has changed:

| Request | Reply |
|---|---|
| `If-None-Match` matches the ETag | 304 Not Modified, with the headers and no body |
| `If-None-Match` does not match | 200 with the item |
| The item was deleted or never existed | 410 or 404, whatever the header says |

The header is a list of entity tags, or `*`, which matches any item that exists. Tags are compared weakly, so `W/"8.12"` matches `"8.12"`. A header that cannot be parsed is ignored, and the reply is 200 with the item.

A version route, such as `.../ver/{ver}`, replies 304 when the tag matches that version, including a tombstone. The latest-version routes of a deleted object still reply 410. For an object, the server reads the object before it compares the ETag, so a 304 saves the transfer of the document but not the read from the database.
