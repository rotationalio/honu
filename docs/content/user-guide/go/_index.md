---
title: Go
weight: 3
---

The Go client is the `go.rtnl.ai/honu/pkg/client` package. How a client connects to a replica, authenticates, and uses TLS is described in [Connecting to Honu](/user-guide/connecting/).

## Creating a client

Pass the [DSN](/user-guide/connecting/) to `client.New`:

```go
cli, err := client.New("honu://honu.example.com/reef?tlsmode=mutual&tlschain=/etc/honu/client.pem")
```

A client whose DSN names no database can manage [databases](/user-guide/go/databases/), but returns `client.ErrNoDatabase` for anything inside one.

## Authentication

A client with credentials is created in the same way as any other client:

```go
cli, err := client.New("honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify&tlscacert=/etc/honu/ca.pem")
if err != nil {
	return err
}
```

The client gets and refreshes tokens as described in [Authentication](/user-guide/connecting/#authentication). A request that is waiting for a token stops waiting when its context is done.

A 401 returned to the caller is a status error with the code 401, which `errors.As` finds in the error.

## Settings in code

The certificates can be set in code with the client options `WithRootCAs`, `WithClientCertificate`, `WithCertificateChain`, and `WithTLSConfig`. Settings in code take [precedence](/user-guide/connecting/#precedence) over the DSN and the environment.
