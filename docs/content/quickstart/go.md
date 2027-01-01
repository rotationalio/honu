---
title: Go Quickstart
weight: 3
---

This page writes an object to HonuDB from Go and reads it back. You need Go 1.27 or later, and the replica from [Run HonuDB](/quickstart/deploy/).

## Install the client

The Go client is the `go.rtnl.ai/honu/pkg/client` package. From the `honu` directory of that page, create a module and add the version of the client that matches the replica:

```bash
go mod init turtles
go get go.rtnl.ai/honu/pkg/client@v0.9.0
```

## Write and read an object

Save this program as `turtles.go` in the `honu` directory:

```go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"go.rtnl.ai/honu/pkg/client"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The DSN says who to connect as, where the replica is, which database to use,
	// and how to verify the replica
	dsn := url.URL{
		Scheme:   "honu",
		User:     url.UserPassword("admin", os.Getenv("HONU_AUTH_ADMIN_PASSWORD")),
		Host:     "localhost:3264",
		Path:     "/reef",
		RawQuery: "tlsmode=verify&tlscacert=certs/ca.pem",
	}

	var cli client.Client
	if cli, err = client.New(dsn.String()); err != nil {
		return err
	}

	// Create the database and a collection in it, unless they exist
	if _, err = cli.CreateDatabase(ctx, &metadata.Database{Name: "reef"}); err != nil && !exists(err) {
		return err
	}

	if _, err = cli.CreateCollection(ctx, &metadata.Collection{Name: "turtles"}); err != nil && !exists(err) {
		return err
	}

	// Write an object: the replica assigns its ID and first version
	turtle := &client.Object{Metadata: &metadata.Metadata{MIME: "application/json"}}
	if turtle.Data, err = json.Marshal(map[string]string{"name": "Crush", "species": "green sea turtle"}); err != nil {
		return err
	}

	var meta *metadata.Metadata
	if meta, err = cli.CreateObject(ctx, "turtles", turtle); err != nil {
		return err
	}
	fmt.Println("wrote", meta.ObjectID, "version", meta.Version.Scalar.String())

	// Read it back
	var obj *client.Object
	if obj, err = cli.RetrieveObject(ctx, "turtles", meta.ObjectID); err != nil {
		return err
	}
	fmt.Println("read", string(obj.Data))
	return nil
}

// exists reports whether the replica refused to create something that already exists.
func exists(err error) bool {
	var status *errors.StatusError
	return errors.As(err, &status) && status.Code == http.StatusConflict
}
```

Then run it, in the shell where you set the admin password, or set `HONU_AUTH_ADMIN_PASSWORD` to that password first:

```bash
go run turtles.go
```

It prints something like:

```text
wrote 01MB932DS0WCCEX6147HY8E11W version 1.1
read {"name":"Crush","species":"green sea turtle"}
```

The program builds the DSN with `url.URL`, which [percent-encodes](/user-guide/connecting/#authentication) the password, so that the password is not saved in the code.

## Next steps

The [Go guide](/user-guide/go/) covers the rest of the client: [databases and collections](/user-guide/go/databases/), [objects](/user-guide/go/objects/), [indexes](/user-guide/go/indexes/), and [errors](/user-guide/go/errors/).
