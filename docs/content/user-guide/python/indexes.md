---
title: Indexes and Queries
weight: 3
---

An index finds the objects of a collection by the value of a field in their documents, without reading every object. The replica computes the index from the documents it stores, so your program only stores documents. How indexes work on the replica is described in [Indexes](/architecture/storage/indexes/).

The examples use a `turtles` collection in the `reef` [database](/user-guide/python/databases/):

```python
from datetime import UTC, datetime

import honu

from honu import Field, FieldType, Index, IndexType

client = honu.Client("honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify")
client.create_collection("turtles")
```

With `honu.AsyncClient`, await the methods on this page, except `query_index`, which you iterate with `async for`.

## Creating indexes

An index has a name, a type, and the field that it is computed from. A `UNIQUE` index allows each value once, and an `INDEX` lets objects share a value. Nested fields are separated by dots, such as `nest.beach`.

```python
client.create_index(
    "turtles", Index("tag", IndexType.UNIQUE, Field("tag", FieldType.STRING))
)
client.create_index(
    "turtles", Index("length", IndexType.INDEX, Field("length", FieldType.INT))
)
client.create_index(
    "turtles", Index("seen", IndexType.INDEX, Field("seen", FieldType.TIME))
)

client.create_object(
    "turtles",
    b'{"tag": "green", "length": 95, "seen": "2026-12-15T00:00:00Z"}',
)
```

The replica fills a new index from the objects that the collection already holds, and writes to the database wait until it finishes. A collection with indexes stores only JSON and [msgpack](/user-guide/python/formats/#msgpack-documents) documents. An object without the field has no entry in the index.

## Queries

`lookup_unique` returns the one object with a value in a `UNIQUE` index, and raises `honu.NotFound` if there is none:

```python
turtle = client.lookup_unique("turtles", "tag", "green")
print(turtle.data)
```

`query_index` returns the objects that match, in order of value, then of object ID. Give one kind of match, or none for every object in the index:

| Match | Returns the objects whose field |
| ----- | ------------------------------- |
| `value=v` | is `v` |
| `prefix=p` | starts with `p`, for `STRING` and `BLOB` fields |
| `start=s, end=e` | is at least `s` and less than `e`; leave either out to leave that end open |

```python
for obj in client.query_index("turtles", "length", value=95):
    print(obj.data)

for obj in client.query_index("turtles", "tag", prefix="gr"):
    print(obj.data)

for obj in client.query_index("turtles", "length", start=90, end=180):
    print(obj.metadata.object_id, obj.data)

# Every turtle seen since a time, without the documents
since = datetime(2026, 12, 14, tzinfo=UTC)
for obj in client.query_index("turtles", "seen", start=since, data=False):
    print(obj.metadata.object_id)
```

A value is a `str`, `bytes`, `int`, `float`, `bool`, `uuid.UUID`, `honu.Timestamp`, or a `datetime` with a time zone, and must suit the type of the field. Give a ULID as a `str`.

The results stream as you read them, like the [lists of objects](/user-guide/python/objects/#lists-of-objects-and-versions): the request is sent when the loop starts, and stopping early closes the stream.

## Managing indexes

Every method names the collection and the index by their IDs or their names:

```python
for index in client.list_indexes("turtles"):
    print(index.name, index.type)

print(client.retrieve_index("turtles", "tag").field)

# Rebuild one index, or all of them, to repair lost entries
client.reindex("turtles", "tag")
client.reindex("turtles")

client.delete_index("turtles", "length")

client.delete_collection("turtles")
client.close()
```

An index cannot be changed: `update_index` accepts only an update that changes nothing. To change one, delete it and create it again.

## Errors

| Error | When |
| ----- | ---- |
| `honu.AlreadyExists` | A write, or a new `UNIQUE` index over stored objects, would repeat a unique value. The new index is then not created. |
| `honu.NotFound` | The index or the collection does not exist, or no object has the value of a lookup. |
| `honu.APIError` | The request is invalid (400), such as an index name that is taken, a change to an index, or a value that does not suit the field. A write of a document that is not JSON or msgpack is a 415, and one with a value that does not suit an index is a 422. |
| `honu.LaniUnrepresentableTime` | A `datetime` in a query has no time zone. |
