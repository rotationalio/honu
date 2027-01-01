---
title: Python
weight: 2
---

The Python client is [pyhonu](https://github.com/rotationalio/pyhonu). How a client connects to a replica, authenticates, and uses TLS is described in [Connecting to Honu](/user-guide/connecting/).

## Creating a client

Pass the [DSN](/user-guide/connecting/) to `honu.Client`, or to `honu.AsyncClient` in asyncio code:

```python
import honu

with honu.Client("honu://honu.example.com/reef?tlsmode=mutual&tlschain=/etc/honu/client.pem") as client:
    client.wait_for_ready()
    print(client.status())
```
