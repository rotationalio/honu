---
title: Databases
weight: 20
---

A Honu replica holds several databases. A database is a named set of collections, stored in its own file and managed apart from every other database, so that two applications can share a replica without sharing a namespace: a `turtles` collection in the `reef` database is a different collection from a `turtles` collection in the `lagoon` database.

Every request for a collection, object, version, or index names its database in the route, and a client names its database in its DSN. A system database called `honu` holds what belongs to the whole replica: the list of databases, the replicas, and the users.

## Routes

Every route for data starts with `/v1/db/{db}`. Each resource has a short name in the route, and the routes nest in the order the resources do: databases hold collections, collections hold objects and indexes, and objects hold versions.

| Resource | Managed at | Accessed at |
|---|---|---|
| Databases | `/v1/db` | `/v1/db/{db}` |
| Collections | `/v1/db/{db}/clct` | `/v1/db/{db}/clct/{clct}` |
| Objects | `/v1/db/{db}/clct/{clct}/obj` | `/v1/db/{db}/clct/{clct}/obj/{obj}` |
| Versions | `/v1/db/{db}/clct/{clct}/obj/{obj}/ver` | `/v1/db/{db}/clct/{clct}/obj/{obj}/ver/{ver}` |
| Indexes | `/v1/db/{db}/clct/{clct}/idx` | `/v1/db/{db}/clct/{clct}/idx/{idx}` |

A route that manages a resource lists its items with `GET` and creates one with `POST`. A route that accesses one item retrieves it with `GET`, updates it with `PUT`, and deletes it with `DELETE`. Restoring an earlier version of an object is a `POST` to its versions.

Actions and views keep their full names after the resource they act on:

| Route | Does |
|---|---|
| `GET /v1/db/{db}/clct/{clct}/count` | Count the objects in the collection |
| `GET .../obj/{obj}/meta` | Retrieve the metadata of the latest version of the object |
| `GET .../obj/{obj}/ver/{ver}/meta` | Retrieve the metadata of a version of the object |
| `POST .../idx/reindex` | Rebuild every index of the collection |
| `POST .../idx/{idx}/reindex` | Rebuild one index |
| `GET .../idx/{idx}/obj` | Query the index for the objects that match a value |

The status route, `/v1/status`, and the health probes, `/healthz`, `/livez`, and `/readyz`, belong to the replica rather than to a database, and stay outside `/v1/db`.

Because the database is always the component after `/v1/db`, no database name can be mistaken for another route, and the router can register every pattern without conflicts.

### Managing databases

| Route | Does | Replies |
|---|---|---|
| `GET /v1/db` | List the databases | 200 with the databases |
| `POST /v1/db` | Create a database | 201 with the database |
| `GET /v1/db/{db}` | Retrieve a database | 200 with the database |
| `DELETE /v1/db/{db}` | Drop a database and all of its collections | 204 |

Creating a database with a name that is already in use returns 409, and an invalid name returns 400. A request to a database that does not exist returns 404, whether it is for the database itself or for anything inside it.

Databases cannot be updated yet. A later version will add `PUT /v1/db/{db}` to change a database's metadata, such as its access controls and the defaults for its new collections. The name of a database will never change, since its ID and its directory on disk are derived from it.

## Conditional requests

A route that retrieves one database, collection, object, or version replies with an `ETag` header: the version of the item in double quotes, such as `"8.12"`. A client that already holds a version sends that ETag in `If-None-Match` to find out whether the item has changed:

| Request | Reply |
|---|---|
| `If-None-Match` matches the ETag | 304 Not Modified, with the headers and no body |
| `If-None-Match` does not match | 200 with the item |
| The item was deleted or never existed | 410 or 404, whatever the header says |

The header is a list of entity tags, or `*`, which matches any item that exists. Tags are compared weakly, so `W/"8.12"` matches `"8.12"`. A header that cannot be parsed is ignored, and the reply is 200 with the item.

A version route, such as `.../ver/{ver}`, replies 304 when the tag matches that version, including a tombstone. The latest-version routes of a deleted object still reply 410. For an object, the server reads the object before it compares the ETag, so a 304 saves the transfer of the document but not the read from the database.

## Database metadata

A database is described by its metadata, which the management routes return and the [catalog](#the-database-catalog) stores. It has the same fields as the metadata of a collection, except for those that only apply to a collection's objects (the publisher, the schema, and the indexes):

| Field | Holds |
|---|---|
| `id` | The ID derived from the database's name |
| `name` | The name, in its canonical lowercase form |
| `version` | The version of the metadata, which replication compares and which is the ETag of the database |
| `owner`, `group`, `permissions`, `acl` | Who may access the database |
| `write_regions` | The regions the database has been written from |
| `encryption`, `compression` | The defaults for new collections that do not set their own |
| `flags` | Settings that are on or off |
| `created`, `modified` | When the database was created and last changed, for people to read |

Version 1 stores these fields but does not act on all of them yet: access controls are enforced once [permissions](#permissions) are added, and new collections do not yet inherit the database's encryption and compression.

## Names

Database, collection, and index names follow the same rules: they contain only letters, digits, underscores, and dashes, and do not start with a digit or a dash.

Names are case-insensitive. Honu stores every name in a canonical form: it first normalizes the name to Unicode NFC, so that a letter typed as one character and the same letter typed as a base letter and an accent are the same, and then lowercases it. A database created as `Reef` is stored and listed as `reef`, and a request for `Reef`, `REEF`, or `reef` finds it. IDs, uniqueness, and file names all use the canonical form.

The name `honu` is reserved for the system database, and so is any name that canonicalizes to it, such as `Honu`. It cannot be created or dropped, it is not listed, and any request to `/v1/db/honu` or a route under it returns 404. Clients have no access to the system database until [permissions](#permissions) are added.

## The DSN

A client connects with a DSN whose path names its database:

```
honu://honu.example.com/reef
```

The client sends that database in the route of every request for a collection, object, version, or index. There is no default database:

- **A DSN without a database**, such as `honu://honu.example.com`, can manage databases: list, create, retrieve, and drop them. Any request for a collection, object, version, or index returns `ErrNoDatabase` without being sent.
- **A DSN with a database** can also manage databases, including retrieving and dropping databases other than its own. Its collections, objects, versions, and indexes are always those of the DSN's database, which the client sends in its canonical form. To work with the collections of another database, create a client whose DSN names it.

## The system database

The `honu` database is created when the replica starts, if it does not exist yet. Every database, including `honu`, has two system collections: `honu_collections` holds the metadata of its collections, and `honu_access_control` holds its access rules. The `honu` database also holds three collections for the whole replica, which need no prefix since nothing else shares its namespace:

- `databases` holds the metadata of each database.
- `replicas` holds the replicas of the network.
- `users` holds the users that can authenticate with the replica.

### The database catalog

Each record in `databases` is a versioned system object, like the metadata of a collection. The ID of a database is derived from its name in the same way that a collection's ID is: it is the 128-bit murmur3 hash of the canonical name, with the top bit set so that it never falls among the system IDs. Replicas that create a database with the same name independently agree on its ID. For example, the ID of the `reef` database is `5FJZAP7ZR45VWHW37SFJ7R8Z8G`.

Creating a database writes its first version. Dropping a database writes a tombstone, removes its files, and keeps the tombstone so that the drop replicates. Creating a database again with the same name writes the next version after the tombstone and starts with no collections.

The catalog keeps every version of a database's record, including its tombstone. How a replica removes old records once a drop has replicated widely enough, without causing data to replicate again, is being designed in sc-42330.

When the replica starts, it opens every database that the catalog lists and that is not dropped.

## Replication

Replication is planned and not yet implemented (sc-42043 to sc-42046). It is designed as follows.

The `databases` collection is part of the `honu` database, which replicates like any other database. A peer learns that a database was created when it receives the database's first version, and creates the database locally. It learns that a database was dropped when it receives the tombstone, and drops the database locally. The usual rules for versions apply: a database that one replica drops while another recreates it ends up in the state of whichever version wins last-writer-wins.

Each database replicates on its own, through anti-entropy over its own collections. Two peers synchronize a database only if both have it.

## Storage on disk

The data directory is set by `HONU_DATA_DIR` and is created if it does not exist. Each database has its own directory inside it, named by the database's canonical name, with a bbolt file of the same name in that directory:

```
$HONU_DATA_DIR/
├── honu/
│   └── honu.db
└── reef/
    └── reef.db
```

Since every name is stored in its canonical form, two databases can never have names that differ only in case or in Unicode normalization, so their directories cannot collide on a file system that ignores either one, as macOS does. A directory for each database leaves room to move collections into their own files, also named by their canonical names, later. Until then, collections are buckets in the database's file, keyed by their IDs.

Dropping a database waits for the transactions that are open on it to finish, closes its file, and removes its directory. Requests that arrive after the drop return 404. A request that was already being served when the database was dropped returns 410 if it tries to start another transaction.

A data file written before databases were added is not converted. Since Honu is in alpha, a replica that upgrades starts with an empty data directory.

## Transactions

Each database is its own bbolt file, so writes to different databases do not wait for each other. Within a database, reads never block and one write transaction runs at a time across all of its collections. Writes to different collections of the same database proceeding independently is planned for v1.1.

## Permissions

Authentication is added in sc-42038, and version 1 does not authorize clients beyond authenticating them. Until permissions are added, any client that can reach the replica can manage every database except `honu`, and no client can reach the `honu` database through the API.
