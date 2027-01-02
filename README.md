# Honu

The Honu Database is an eventually consistent replicated document database that intended for large systems that are distributed globally. Honu uses smart anti-entropy replication to quickly replicate collections across multiple nodes.

Smart anti-entropy uses reinforcement learning with multi-armed bandits to optimize replication. Adaptive consistency reduces costs (ingress and egress data transfer) as well as improves consistency by lowering the likelihood of stale reads or forked writes.

The goal of the database is to provide scalable data retrieval both in terms of number of nodes (e.g. scale to 100s of nodes) and amount of data (hundreds of terabytes). In addition to scale, this database provides data access controls, privacy and provenance, and other security related features. In short, HonuDB is a distributed data governance database for machine learning and artificial intelligence workloads.

The documentation for using, operating, and contributing to Honu is at [honudb.dev](https://honudb.dev/). It includes how to [connect to a replica](https://honudb.dev/user-guide/connecting/) with a DSN and certificates, and the architecture of the database, such as how it [stores objects](https://honudb.dev/architecture/storage/) and [indexes them](https://honudb.dev/architecture/storage/indexes/).

## Getting Started

These steps run a single Honu replica on your machine, rebuilding and restarting it whenever you change the code.

You will need:

- [Go](https://go.dev/dl/) 1.27.4 or later (see `go.mod`)
- [air](https://github.com/air-verse/air), which rebuilds and restarts the replica when a Go file changes: `go install github.com/air-verse/air@latest`
- [msgp](https://github.com/tinylib/msgp), which generates the msgpack code for the API types: `go install github.com/tinylib/msgp@latest`
- [staticcheck](https://staticcheck.dev/), the linter that CI runs: `go install honnef.co/go/tools/cmd/staticcheck@latest`
- [cspell](https://cspell.org/) to check the spelling of code and documentation, and [Hugo](https://gohugo.io/) 0.172.2 or later to build the documentation, if you work on either

### Run a replica

The replica reads its configuration from `HONU_` environment variables, and loads them from a `.env` file in the working directory if there is one. Copy the template to create your `.env`; it is ignored by git:

```
cp .env.template .env
```

The template runs the replica in cleartext on `127.0.0.1:3264`, with console logging, and stores its databases in `tmp/honu`, one directory for each database. A replica with no users creates an admin user, which the template names `admin` with the password `honudb-dev`, for development only. To see every setting and its environment variable, run `go run ./cmd/honudb config`. To run a replica from the container image instead, follow [Run HonuDB](https://honudb.dev/quickstart/deploy/).

Then start the replica with air:

```
air
```

Air builds `cmd/honudb` into `tmp/bin/honudb` and runs `honudb serve`, then rebuilds and restarts it whenever you save a Go file (see `.air.toml`). To check that the replica is running:

```
curl http://127.0.0.1:3264/v1/status
```

A new replica has no databases to store collections in. To create one, first exchange the admin's username and password for a token:

```
TOKEN=$(curl -s -X POST http://127.0.0.1:3264/v1/authenticate -H "Content-Type: application/json" -d '{"username": "admin", "password": "honudb-dev"}' | sed -E 's/.*"token":"([^"]+)".*/\1/')
```

Then create the database:

```
curl -X POST http://127.0.0.1:3264/v1/db -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{"name": "reef"}'
```

Use the database's name in the routes and in the DSN of a client, such as `honu://admin:honudb@127.0.0.1:3264/reef?tlsmode=disable`.

To start over with no databases, stop air and delete `tmp/honu`.

### Run the tests

CI generates code, lints, and runs the tests with the race detector; run the same checks before you commit:

```
go generate ./...
gofmt -s -l .
staticcheck ./...
go test -race ./...
```

`go generate` is needed only after you change a type that has generated msgpack code (a file with `//go:generate msgp`). Many tests start a real replica with `pkg/honutest`, which listens on a random local port and stores its data in a temporary directory, so they do not need a replica of your own. The serialization benchmarks, and how to reproduce them, are described in the [lani benchmarks](https://honudb.dev/architecture/lani/benchmarks/).

Clients in other languages test their encoders against golden test vectors: the [lani vectors](https://honudb.dev/architecture/lani/golden-vectors/) and the [msgpack vectors](https://honudb.dev/architecture/msgpack/#golden-vectors). If you change how a type is encoded, or add a vector, regenerate both archives; a test fails if a checked-in archive is out of date:

```
go run ./cmd/golden
```

### Work on the documentation

The documentation at [honudb.dev](https://honudb.dev/) is a Hugo site in `docs`, built with the [Hextra](https://imfing.github.io/hextra/) theme. Hextra is a Hugo module, declared in `docs/go.mod`, so Hugo uses Go to download it the first time you build the site. To preview the documentation as you edit it, run Hugo's server in the `docs` directory:

```
cd docs
hugo server
```

CI builds the site with Hugo 0.172.2 on every pull request that changes `docs`, and fails on any warning. To run the same check locally:

```
hugo --gc --minify --panicOnWarning --renderToMemory
```

To update Hextra, run `hugo mod get -u github.com/imfing/hextra` and then `hugo mod tidy` in `docs`. Before you change the site's colors or styles, read [`docs/DESIGN.md`](docs/DESIGN.md).

### Repository layout

| Path | Contents |
| ---- | -------- |
| `cmd/honudb` | The `honudb` command, which runs a replica (`serve`) and prints its configuration (`config`) |
| `cmd/golden` | Generates the golden test vectors that clients in other languages test their encodings against |
| `pkg/server` | The HTTP/2 REST API: routes, handlers, streamed lists, and TLS; `handler`, `middleware`, `render`, and `response` hold its building blocks |
| `pkg/store` | The storage engine on bbolt: collections, objects, and their versions; `iterator`, `keys`, `lamport`, `object`, and `options` hold its parts |
| `pkg/api/v1` | The types that the server and client send over the wire |
| `pkg/client` | The Go client for the REST API |
| `pkg/honutest` | Runs a Honu server for tests, in this module or in programs that use the client |
| `pkg/metadata` | Object and collection metadata, and the other types stored with them |
| `pkg/lani` | Lani, Honu's binary serialization format; `golden` generates its golden test vectors |
| `pkg/msgpack` | `golden` generates the msgpack golden test vectors; the msgpack code itself is generated next to each type |
| `pkg/index` | Indexes on collections |
| `pkg/config` | The replica's configuration, loaded from `HONU_` environment variables |
| `pkg/certs` | Loads the TLS certificate chain of a replica; `certstest` creates certificates for tests |
| `pkg/errors`, `pkg/logger`, `pkg/mime`, `pkg/tracing` | Shared errors, logging, media types, and request IDs |
| `docs` | The Hugo site published at [honudb.dev](https://honudb.dev/) |
