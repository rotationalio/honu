---
title: Getting Started
weight: -20
---

HonuDB is an open source document database that keeps every version of what you store. You organize data into databases and collections of _objects_. An object is a document of any kind, such as JSON, msgpack, text, or an image, and every write adds a version of it. The server maintains indexes that find objects by the values of their fields, and clients for Python and Go connect to it over HTTP/2, with TLS and authentication.

A Honu server is called a _replica_. Honu is designed to replicate data between replicas around the world, but replication is not available yet, so today each database lives on one replica. Honu suits data that is made of separate documents and whose history matters, such as the records and files of a dataset that changes over time.

## Quickstart

To try HonuDB out, run a replica locally, then connect to it from your program written in either Go or Python using our quickstart guides.

1. [**Run HonuDB**](/quickstart/deploy/): run a replica from the container image, with TLS, a user, and a database. Start here, since the other two paths need a replica.
2. [**Python Quickstart**](/quickstart/python/) with pyhonu.
3. [**Go Quickstart**](/quickstart/go/) with the Go client.

{{< callout type="warning" emoji="🔥" >}}
**We're still in development**\
HonuDB is still in a Beta development phase and its APIs may change before the 1.0.0 release. However, it is ready to be used and we're excited that you're excited to try it out; if you're willing to be a Beta tester, please get in [contact with us](https://rotational.io/contact/)!
{{< /callout >}}

## Documentation

{{< doc-contents >}}

### How To Use This Documentation

- **To run HonuDB**, try it with [Run HonuDB](/quickstart/deploy/), then choose how to run it in a production environment in [Deployment](/deployment/).
- **To use HonuDB from a program**, follow the [Python](/quickstart/python/) or [Go](/quickstart/go/) quickstart, then read the [User Guide](/user-guide/).
- **To develop HonuDB or write a client**, read [Architecture](/architecture/), which describes the API, the storage engine, and the serialization formats.
- **To contribute**, start with [Contributing](/contributing/).

### Updating the Documentation

This site covers the whole HonuDB ecosystem: the database and its clients.

| Repository | Holds |
| ---------- | ----- |
| [rotationalio/honu](https://github.com/rotationalio/honu) | The database, the Go client, and this documentation |
| [rotationalio/pyhonu](https://github.com/rotationalio/pyhonu) | The Python client |
| [rotationalio/helm-charts](https://github.com/rotationalio/helm-charts) | The Helm chart for Kubernetes |

The pages are in `docs/content/` of the `honu` repository, and honudb.dev is published from its `main` branch. A change in any of these repositories that affects users needs a pull request to `honu` that updates these pages. [Contributing](/contributing/#documentation) explains how.

**AI agents:** before you change anything, read the `AGENTS.md` file at the root of each repository that you work in, and follow it. The `helm-charts` repository has none, so follow its `README.md`.
