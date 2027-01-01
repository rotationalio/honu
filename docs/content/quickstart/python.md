---
title: HonuDB with Python
weight: 2
---

This page writes an object to HonuDB from Python and reads it back. You need Python 3.12 or later, and the replica from [Deploy HonuDB](/quickstart/deploy/).

## Install the client

The Python client is [pyhonu](https://github.com/rotationalio/pyhonu), in a package named `honudb`. From the `honu` directory of the deploy page, install it in a virtual environment:

```bash
python3 -m venv .venv
source .venv/bin/activate
pip install "honudb>=1.0"
```

## Write and read an object

Save this program as `turtles.py` in the `honu` directory:

```python
import json
import os

import honu

# The DSN says where the replica is, which database to use, and how to verify it
dsn = "honu://localhost:3264/reef?tlsmode=verify&tlscacert=certs/ca.pem"
password = os.environ["HONU_AUTH_ADMIN_PASSWORD"]

with honu.Client(dsn, username="admin", password=password) as client:
    # Create the database and a collection in it, unless they exist
    try:
        client.create_database("reef")
    except honu.AlreadyExists:
        pass

    try:
        client.create_collection("turtles")
    except honu.AlreadyExists:
        pass

    # Write an object: the replica assigns its ID and first version
    turtle = {"name": "Crush", "species": "green sea turtle"}
    meta = client.create_object("turtles", json.dumps(turtle).encode())
    print("wrote", meta.object_id, "version", meta.version.scalar)

    # Read it back
    obj = client.retrieve_object("turtles", meta.object_id)
    print("read", json.loads(obj.data))
```

Then run it, in the shell where you set the admin password, or set `HONU_AUTH_ADMIN_PASSWORD` to that password first:

```bash
python turtles.py
```

It prints something like:

```text
wrote 01MB92Q555T8HQC19QHT29DBJM version 1.1
read {'name': 'Crush', 'species': 'green sea turtle'}
```

The program passes the password separately from the DSN, so that it is not saved in the code and needs no [percent-encoding](/user-guide/connecting/#authentication).

## Next steps

The [Python guide](/user-guide/python/) covers the rest of the client: [databases and collections](/user-guide/python/databases/), [object versions, lists, and deletes](/user-guide/python/objects/), [indexes](/user-guide/python/indexes/), and [errors](/user-guide/python/errors/).
