---
title: Connecting to Honu
weight: -10
---

A client connects to a Honu replica with a DSN (data source name), a URL that gives the address of the replica and how to connect to it. The Go client (`go.rtnl.ai/honu/pkg/client`) and the Python client (pyhonu) accept the same DSNs, options, and environment variables, so a program is configured the same way whichever client it uses.

```text
honu://host[:port][/database][?option=value&...]
```

The scheme is `honu`, or its alias `honudb`, and is not case sensitive. The port defaults to 3264, the default port of a Honu replica. A username and password can be given in the DSN, as in `honu://user:password@host/reef`, for authenticating with the replica.

The path of the DSN names the [database](/architecture/databases/) that the client works in: every collection, object, and index that the client reads or writes belongs to that database. Database names are not case sensitive. There is no default database, so a client whose DSN has no path can manage databases but returns `ErrNoDatabase` for anything inside one. Any client can list, create, retrieve, and drop databases, including databases other than its own; to work with the collections of another database, create a client whose DSN names it.

In Go, pass the DSN to `client.New`:

```go
cli, err := client.New("honu://honu.example.com/reef?tlsmode=mutual&tlschain=/etc/honu/client.pem")
```

In Python, pass the same DSN to `honu.Client`, or to `honu.AsyncClient` in asyncio code:

```python
import honu

with honu.Client("honu://honu.example.com/reef?tlsmode=mutual&tlschain=/etc/honu/client.pem") as client:
    client.wait_for_ready()
    print(client.status())
```

## Databases

The Go client manages databases with these methods, whether or not its DSN names a database. Names are matched without regard to case, and the system database `honu` cannot be listed, created, retrieved, or dropped.

| Method | Does |
| ------ | ---- |
| `ListDatabases(ctx)` | Lists the databases on the replica. |
| `CreateDatabase(ctx, db)` | Creates a database with no collections; 409 if the name is in use. |
| `RetrieveDatabase(ctx, name, opts...)` | Retrieves the metadata of a database, optionally only if it has changed (see [Conditional retrieves](#conditional-retrieves)). |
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

## Conditional retrieves

A retrieve of a database, collection, object, metadata, or version can be conditional. The client sends the version it already holds in the `If-None-Match` request header, and the replica replies 304 Not Modified, with no body, if the item has not changed since that version.

The header takes one of these values:

- `*`, which matches any item that exists.
- One or more entity tags, separated by commas. An entity tag is a version in double quotes, such as `"8.12"`. A weak tag, `W/"8.12"`, matches the same version.

A malformed header is ignored, and the replica returns the item as it would without the header. A missing item still returns its error, such as 404, whatever the header says. See [Conditional requests](/architecture/api/#conditional-requests) for how the replica compares the versions.

### Go

The Go client sets the header with the `client.IfNoneMatch` option, which the retrieve methods for databases, collections, objects, metadata, and versions accept. Pass the version you already hold as a `lamport.Scalar` (or a pointer to one), such as `db.Version.Scalar`, or as a string in the form `PID.VID`, such as `"8.12"`. The client adds the quotes, so do not quote the string yourself. A string that is not in that form, including one that is already quoted, returns `client.ErrInvalidETag` before the request is sent. Pass `"*"` to match any item that exists. Several versions can be given in one option, and several options are combined.

When the item has not changed, the client returns a nil value and `client.ErrNotModified`, so you keep the copy you have:

```go
// reefVersion is the lamport.Scalar of a version that an earlier retrieve returned.
meta, err := cli.RetrieveDatabase(ctx, "reef", client.IfNoneMatch(reefVersion))
if errors.Is(err, client.ErrNotModified) {
	// The database has not changed since reefVersion; keep the metadata you have.
}
```

### Python

Coming soon. The Python client does not send `If-None-Match` yet.

## Options

| Option | Value |
| ------ | ----- |
| `tlsmode` | How the client uses TLS: `disable`, `prefer` (the default), `require`, `verify`, or `mutual` (see [TLS modes](#tls-modes)). |
| `timeout` | A duration, such as `30s`, that limits each request. By default requests have no timeout, because a timeout would also cut off a long stream. |
| `tlschain` | A certificate chain file to connect with (see [Certificates](#certificates)). |
| `tlscert`, `tlskey` | A client certificate and its private key, as separate PEM files. |
| `tlscacert` | A PEM bundle of the certificate authorities that verify the replica. |

## TLS modes

Every connection over TLS uses TLS 1.3 or later.

| Mode | Behavior |
| ---- | -------- |
| `disable` | Connects in cleartext, without TLS. |
| `prefer` | Connects with TLS if the replica supports it, and in cleartext if it does not. The replica's certificate is not verified. |
| `require` | Connects with TLS and fails if the replica does not support it. The connection is encrypted, but the replica's certificate is not verified, so it does not protect against an attacker who impersonates the replica. |
| `verify` | Connects with TLS and verifies that the replica's certificate is issued by a trusted certificate authority for its hostname. |
| `mutual` | Connects as `verify` does and also presents a client certificate, for a replica that verifies its clients (mutual TLS). |

## Certificates

The `verify` and `mutual` modes need certificate authorities to trust, and `mutual` also needs a client certificate. Supply them in one of these ways:

- **A certificate chain file** (`tlschain`). This is the preferred way to supply a client certificate. The file has the format a replica uses for its own certificate: the leaf certificate, any intermediate CA certificates, the root CA certificate, and the leaf's private key, in that order, in one PEM file. The client presents the leaf certificate and trusts the certificate authorities of the chain.
- **A certificate and key** (`tlscert` and `tlskey`), as separate PEM files. They must be given together, and cannot be combined with `tlschain` in the same DSN or environment.
- **A CA bundle** (`tlscacert`), a PEM file of the certificate authorities that verify the replica. Without one, the client trusts the system's certificate authorities. Given with `tlschain`, the bundle takes the place of the chain's certificate authorities.

For example, a client that verifies its replica against a private CA and presents its own certificate:

```text
honu://honu.example.com/reef?tlsmode=mutual&tlscacert=/etc/honu/ca.pem&tlscert=/etc/honu/client.crt&tlskey=/etc/honu/client.key
```

A DSN with certificate options and `tlsmode=disable` is rejected.

### Environment variables

The certificate paths can also be set in the environment, so that a deployed program can change its certificates without changing its DSN:

| Environment variable | DSN option |
| -------------------- | ---------- |
| `HONU_CLIENT_TLS_CHAIN` | `tlschain` |
| `HONU_CLIENT_TLS_CERT` | `tlscert` |
| `HONU_CLIENT_TLS_KEY` | `tlskey` |
| `HONU_CLIENT_TLS_CA_CERT` | `tlscacert` |

The client ignores these variables when `tlsmode` is `disable`. The `CLIENT` in their names keeps them apart from the replica's own settings, such as `HONU_TLS_CHAIN_PATH`, so a client run on a replica's host does not use the replica's certificate by accident.

### Precedence

Settings in code take precedence over DSN options, which take precedence over environment variables. In Go, the settings in code are `ClientOption`s such as `WithRootCAs`, `WithClientCertificate`, `WithCertificateChain`, and `WithTLSConfig`; in Python, they are keyword arguments.

The certificate authorities and the client certificate are decided separately: each comes from the first of these that sets it. For example, with `HONU_CLIENT_TLS_CA_CERT` in the environment and `tlschain` in the DSN, the client presents the chain's leaf certificate and trusts the chain's certificate authorities, because the DSN sets both. With `tlscert` and `tlskey` in the DSN instead, the client presents that certificate and trusts the CA bundle from the environment, because the DSN does not set certificate authorities.
