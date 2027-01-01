---
title: User Guide
description: Using HonuDB from your programs, with the Python and Go clients.
weight: -10
---

HonuDB is a document database that keeps every version of what you store. This guide is for people who use it from their programs, through the [Python](/user-guide/python/) or [Go](/user-guide/go/) client.

{{< callout type="warning" >}}
HonuDB is in alpha. Its API and the files it writes can change between releases without a way to convert old data, so do not use it for data that you cannot recreate.
{{< /callout >}}

## What Honu does

A Honu server, called a _replica_, holds your data and serves it to clients over HTTP/2. The data is organized in four levels:

- A **database** is a named set of collections, stored apart from every other database.
- A **collection** is a named set of objects.
- An **object** is a document of any kind, such as JSON, msgpack, text, or an image, stored as bytes with its MIME type.
- A **version** is one state of an object. Every write adds a version and keeps the earlier ones.

Clients find an object by its ID, or by the value of a field with an **index**. The replica builds and updates indexes itself, from the JSON or msgpack documents that you store.

## Why use it

- **History is built in.** You can read the versions of an object and restore an earlier one, and a delete keeps them. Only destroying an object or dropping its collection or database removes its history.
- **Concurrent writers do not silently overwrite each other.** An update can name the version that it expects to replace, and fails if someone else has written since.
- **Indexes stay correct.** The replica updates them in the same transaction as each write, so a program never has to keep them in step with its documents.
- **Large results do not fill memory.** Lists and queries stream their results as you read them.
- **Connections can be secured.** A replica authenticates its users, and supports TLS 1.3 and client certificates.

## When to use it

Honu suits data that is made of separate documents and whose history matters, such as the records and files of a dataset that changes over time.

Choose something else, or wait, if you need any of the following, which Honu does not have today:

| You need | Today |
| -------- | ----- |
| Copies of the data on several servers | A database lives on one replica. Replication between replicas is planned. |
| Permissions for each user | Every authenticated client can read, change, and drop every database. |
| Backups made by the database | Back up the data directory of the replica yourself, while the replica is stopped. |
| Queries across fields or collections | An index query matches one field of one collection: a value, a prefix, or a range. |
| Transactions over several objects | Each write changes one object. |
| Vector or semantic search | Not available. |

## Using Honu effectively

**Give each application its own database.** Databases do not share names, and a write to one does not wait for writes to another. Within one database, reads never wait, but writes happen one at a time.

**Store documents that you want to query as JSON or msgpack.** A collection with indexes accepts only these two formats. Msgpack is smaller and has types for times, bytes, and IDs. Put large files, such as images, in a collection without indexes, and keep the fields that describe them in an indexed collection. A document can be at most 16 MiB, unless the replica sets `HONU_MAX_DOCUMENT_SIZE`.

**Choose indexes early.** You can add an index later, and Honu fills it from the stored objects, but writes to the database wait until it finishes. Use a UNIQUE index for a value that only one object may have, such as a serial number.

**Plan for history to grow.** Every version takes space until its object is destroyed or its collection is dropped, and Honu does not prune old versions. Avoid rewriting an object very often, such as on every tick of a counter.

**Check the version when you update.** If several programs write the same object, pass the version that you read as the expected version. When the update fails, read the object again and reapply your change.

**Keep what you have already read.** A [conditional retrieve](/architecture/api/#conditional-requests) sends the version that you hold, and the replica sends the document only if it has changed.

**Protect your credentials.** Connect with `tlsmode=verify` or `tlsmode=mutual` whenever a password is sent (see [Credentials and TLS](/user-guide/connecting/#credentials-and-tls)). A replica creates its admin user from `HONU_AUTH_ADMIN_USERNAME` and `HONU_AUTH_ADMIN_PASSWORD` when it starts with no users, so set a strong password before that first start.

## Contents

Start with [Connecting to Honu](/user-guide/connecting/), then follow the pages for your language.

{{< user-guide-contents >}}

To run a replica of your own, follow [Run HonuDB](/quickstart/deploy/).
