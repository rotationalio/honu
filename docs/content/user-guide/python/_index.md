---
title: Python
weight: 2
---

The Python client is [pyhonu](https://github.com/rotationalio/pyhonu). It has a blocking client, `honu.Client`, and an asyncio client, `honu.AsyncClient`, with the same methods and behavior. How a client connects to a replica, authenticates, and uses TLS is described in [Connecting to Honu](/user-guide/connecting/).

## Installation

pyhonu needs Python 3.12 or later. The package is named `honudb` and is imported as `honu`:

```bash
pip install honudb
```

## Creating a client

Pass the [DSN](/user-guide/connecting/) to `honu.Client`. Use it in a `with` block, which closes its connections at the end:

```python
import honu

with honu.Client("honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify") as client:
    client.wait_for_ready()
    print(client.status())
```

`wait_for_ready` retries until the replica replies to a status request, which helps when a program starts at the same time as its replica. It waits up to 5 minutes, or the number of seconds in its `timeout` argument, and then raises `honu.NotReady`. A replica in maintenance mode is not ready.

In asyncio code, use `honu.AsyncClient` in an `async with` block and await its methods:

```python
import asyncio

import honu


async def main():
    async with honu.AsyncClient("honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify") as client:
        await client.wait_for_ready()
        print(await client.status())


asyncio.run(main())
```

Without a `with` block, call `close`, or await it on an asyncio client, when you have finished. A client that is used after it is closed raises `honu.ClientClosed`.

A client whose DSN names no database can manage [databases](/user-guide/python/databases/), but raises `honu.NoDatabase` for anything inside one.

## Authentication

Give the client a username and password in the DSN, or as the `username` and `password` arguments, which need no percent-encoding:

```python
client = honu.Client(
    "honu://honu.example.com/reef?tlsmode=verify",
    username="admin",
    password="correct horse",
)
```

Each argument overrides the matching part of the DSN. A username without a password, or a password without a username, raises `honu.IncompleteCredentials`.

The client gets and refreshes tokens as described in [Authentication](/user-guide/connecting/#authentication). These errors come from authentication:

| Error | When |
| ----- | ---- |
| `honu.NotAuthenticated` | The username or password is wrong, or the client has none. |
| `honu.PermissionDenied` | The replica does not permit the request. |
| `honu.ServiceUnavailable` | The replica is busy with other authentication requests; try again. |

## Timeouts

Requests have no timeout by default. Set one in seconds with the `timeout` argument, or as a duration with the DSN's `timeout` option, such as `?timeout=30s`. The argument overrides the DSN, and `0` means no timeout.

```python
client = honu.Client("honu://honu.example.com/reef?tlsmode=verify", timeout=10)
```

The timeout limits each step of a request: connecting, sending, and each read of the reply. A long [stream](/user-guide/python/objects/) is not cut off while the replica keeps sending it, but the whole request can take longer than the timeout. A request that times out raises `honu.RequestTimeout`, which is a `honu.RequestFailed` and a `TimeoutError`.

## Settings in code

The certificates can be set with keyword arguments of either client. Each takes the path of a PEM file, and corresponds to a DSN option:

| Argument | DSN option | File |
| -------- | ---------- | ---- |
| `tls_chain` | `tlschain` | A certificate chain with the client's certificate, its CAs, and its key |
| `tls_cert` | `tlscert` | A client certificate |
| `tls_key` | `tlskey` | The key of the client certificate |
| `tls_ca_cert` | `tlscacert` | The certificate authorities that verify the replica |

For example, mutual TLS with a certificate chain:

```python
client = honu.Client("honu://honu.example.com/reef?tlsmode=mutual", tls_chain="/etc/honu/client.pem")
```

Arguments take [precedence](/user-guide/connecting/#precedence) over the DSN and the environment.

For any other TLS configuration, pass your own `ssl.SSLContext` as `ssl_context`:

```python
import ssl

import honu

context = ssl.create_default_context(cafile="/etc/honu/ca.pem")
context.minimum_version = ssl.TLSVersion.TLSv1_3

client = honu.Client("honu://honu.example.com/reef?tlsmode=verify", ssl_context=context)
```

The client uses the context as it is, so the context decides what is verified, whatever the `tlsmode` says, and the certificate environment variables are ignored. Combining `ssl_context` with certificate arguments or DSN certificate options raises `honu.TLSOptionsConflict`, and combining it with `tlsmode=disable` raises `honu.TLSDisabled`.
