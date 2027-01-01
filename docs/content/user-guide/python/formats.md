---
title: Formats
weight: 4
---

Two choices about formats are separate: how the client talks to the replica, and how you encode your documents. This page covers both, and the lani encoding underneath.

The examples use the `ducks` collection of the `reef` [database](/user-guide/python/databases/):

```python
import honu

dsn = "honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify"
client = honu.Client(dsn)
```

## Request and reply formats

The client sends requests and accepts replies in [lani](#lani) by default. The `format` argument chooses msgpack or JSON instead:

```python
with honu.Client(dsn, format="json") as json_client:
    print(json_client.status())
```

`format` accepts `lani`, `msgpack`, `json`, or their media types (`application/honu+lani`, `application/msgpack`, and `application/json`), in any case. Any other value raises `honu.InvalidFormat`. The format does not change your documents.

A value that has no encoding in the chosen format is sent or accepted as JSON. With `format="msgpack"`, for example, object metadata is JSON. Lists of objects and versions are always lani.

## Msgpack documents

[Msgpack](https://msgpack.org/) is a compact binary encoding of data like JSON's, which Honu can [index](/user-guide/python/indexes/). `honu.encode_msgpack` returns a document and its MIME type, which you can pass to `create_object` or `update_object`. `honu.decode_msgpack` decodes the document of a retrieved or listed object:

```python
from datetime import UTC, datetime
from dataclasses import dataclass


@dataclass
class Duck:
    name: str
    banded: datetime


duck = Duck("mallard", datetime(2026, 4, 12, 7, 30, tzinfo=UTC))

meta = client.create_object("ducks", *honu.encode_msgpack(duck))
obj = client.retrieve_object("ducks", meta.object_id)

fields = honu.decode_msgpack(obj)
assert Duck(**fields) == duck
```

You can encode `None`, booleans, numbers, strings, bytes, lists, tuples, dicts, datetimes, and `honu.Timestamp`. Dataclasses, named tuples, and objects with an `asdict` or `_asdict` method are stored as maps. Decoding returns a `dict` for a map and a `list` for an array, so rebuild your own types yourself. The map keys are your field names, so a Go program reading the document needs matching `msg` tags on its struct.

Times need care when other programs read your documents:

- A time is written as msgpack **extension type 5**, as the Go client's [msgp](https://github.com/tinylib/msgp) library writes it: int64 seconds since the Unix epoch and int32 nanoseconds, big-endian. It is not the standard msgpack timestamp (type -1), so other msgpack libraries need a hook to read it. `decode_msgpack` reads both.
- A `datetime` must have a time zone, and is decoded in UTC.
- A `datetime` holds only microseconds, so finer nanoseconds that Go wrote are dropped.

| Error | When |
| ----- | ---- |
| `honu.UnencodableDocument` | A value cannot be encoded. |
| `honu.NotMsgpack` | The object's MIME type is not `application/msgpack`. |
| `honu.InvalidMsgpack` | The document cannot be decoded. |
| `honu.MsgpackTrailingData` | The document has data after its value. It is a kind of `honu.InvalidMsgpack`. |

## Lani

[Lani](/architecture/lani/) is the binary format that Honu stores metadata in. Most programs never use it directly. To read or write it yourself, use `honu.lani`:

```python
from honu import Scalar
from honu.lani import marshal, unmarshal

data = marshal(Scalar(8, 12))  # b"\x02\x08\x0c": the size 2, then the PID and VID
scalar = unmarshal(data, Scalar)
```

`marshal` returns a frame: the size of the encoding, followed by the encoding. To split a stream into frames as its chunks arrive, feed the chunks to a `honu.lani.FrameReader` and iterate over it. Data that cannot be encoded or decoded raises a subclass of `honu.LaniError`.

Lani has no field names, so a type writes its fields in a fixed order with an `Encoder`, in an `encode_lani` method, and reads them back in the same order with a `Decoder`, in a `decode_lani` class method. The metadata types, the API replies, and the authentication types of `honu` all have these methods.

### Times

Lani writes a time as int64 nanoseconds since the Unix epoch. The `created` and `modified` times of databases, collections, objects, and versions are `honu.Timestamp` values, which keep the nanoseconds that a `datetime` cannot:

```python
from honu import Timestamp

ts = Timestamp.parse("2025-09-16T12:00:00.123456789Z")
print(ts)  # 2025-09-16T12:00:00.123456789Z
print(ts.to_datetime())  # 2025-09-16 12:00:00.123456+00:00
print(Timestamp.from_datetime(datetime.now(UTC)))

client.close()
```

### Streams and lists

An object encodes as the storage version, the document, and the metadata. `honu.streams` reads the replies that hold many of these values:

- An **object stream** is a stored object for each object, then a `honu.StreamStatus`. `ObjectStreamReader` returns the objects as they complete, and its `close` method returns the status, or raises `honu.LaniTruncated` if the stream ended early.
- A **collection list** is a frame for each collection. `CollectionListReader` returns the collections as they complete.

```python
from honu.streams import ObjectStreamReader


def read_object_ids(chunks):
    reader = ObjectStreamReader()
    for chunk in chunks:
        reader.feed(chunk)
        for obj in reader:
            yield obj.metadata.object_id
    reader.close()
```
