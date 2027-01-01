---
title: Objects
weight: 2
---

An object is a document in a collection, stored as bytes with its MIME type. Every write adds a version of the object. This page writes, reads, lists, and removes objects and their versions.

The examples use the `ducks` collection of the `reef` [database](/user-guide/python/databases/):

```python
import json

import honu

client = honu.Client("honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify")
```

With `honu.AsyncClient`, await the methods on this page. [Lists](#lists-of-objects-and-versions) are the exception.

## Creating and updating

```python
# The replica assigns the object's ID and first version
meta = client.create_object("ducks", b'{"name": "Mallard"}')
print(meta.object_id, meta.version.scalar, meta.mime)
first = meta.version.scalar

# Add a version, only if no one else has written one since
meta = client.update_object(
    "ducks", meta.object_id, b'{"name": "Teal"}', expected=meta.version.scalar
)
```

Without `expected`, an update replaces whatever the latest version is. With it, the update raises `honu.VersionMismatch` if the latest version is a different one. Read the object again and reapply your change.

The client detects the MIME type of a document: a JSON object or array is `application/json`, other UTF-8 text is `text/plain; charset=utf-8`, and binary formats such as PNG and PDF are recognized by their first bytes. To store another type, pass it as the third argument, such as `"text/csv"`.

Both methods accept `schema` (a `honu.SchemaVersion`), `owner`, and `group` keyword arguments. `create_object` also accepts an `object_id` to store the object under. Object IDs are ULIDs, such as `01KCDH9B8XQ0A1N7V5JZQ2R3T0`, and any other ID raises `honu.InvalidRequest`.

## Retrieving

```python
obj = client.retrieve_object("ducks", meta.object_id)
duck = json.loads(obj.data)

# All of the metadata, without the document
meta = client.retrieve_metadata("ducks", meta.object_id)

print(client.object_exists("ducks", meta.object_id))  # ObjectState.LIVE
print(client.count_objects("ducks"))
```

The metadata of `obj` comes from the headers of the reply, which leave out some fields, such as the collection ID. `retrieve_metadata` returns all of them.

`object_exists` returns `honu.ObjectState.LIVE`, `DELETED`, or `NOT_FOUND` without reading the document. It also returns `NOT_FOUND` when the collection does not exist.

## Versions

A version is named by its scalar, such as `1.2`, which is a `honu.Scalar`. The examples use `first`, the scalar of the version created above:

```python
# Read an earlier version, or only its metadata
old = client.retrieve_version("ducks", meta.object_id, first)
old_meta = client.retrieve_version_metadata("ducks", meta.object_id, first)

# Write a new version with its document and metadata
meta = client.restore_version("ducks", meta.object_id, first)
```

A version that was never stored raises `honu.NotFound`.

## Lists of objects and versions

`list_objects` returns the latest version of each object in a collection, in order of object ID. `list_versions` returns every version of one object, newest first, including versions that delete it.

```python
for obj in client.list_objects("ducks"):
    print(obj.metadata.object_id, obj.data)

for obj in client.list_versions("ducks", meta.object_id):
    print(obj.metadata.version.scalar)

# Stop early: leaving the with block closes the stream
with client.list_objects("ducks") as objects:
    first_object = next(objects)
```

`list_objects` also accepts these keyword arguments:

| Argument | Effect |
| -------- | ------ |
| `start` | Begins the list at an object ID. |
| `tombstones=True` | Includes deleted objects, as versions with no document. |
| `destroyed=True` | Includes deleted and destroyed objects. |

Both lists stream from the replica as you read them, so a long list is never held in memory at once. The request is sent when the iteration starts, so errors such as `honu.NotFound` are raised by the loop, not by the call. A list that is cut off raises an error, such as `honu.LaniTruncated`, so a partial list is never mistaken for a complete one.

A blocking `for` loop that stops early closes the stream once the stream is no longer used. An asyncio client closes it later, so use `async with` or call `aclose()` to close it at once. Do not await `list_objects` or `list_versions` themselves:

```python
async def first_duck(client: honu.AsyncClient):
    async with client.list_objects("ducks") as objects:
        async for obj in objects:
            return obj
```

## Conditional retrieves

A retrieve can ask for an item only if it has changed. Pass the version you already hold as `if_none_match`:

```python
meta = client.retrieve_metadata("ducks", meta.object_id)

try:
    meta = client.retrieve_metadata(
        "ducks", meta.object_id, if_none_match=meta.version.scalar
    )
except honu.NotModified:
    pass  # Nothing has changed; keep the metadata you have
```

If the version still matches, the replica sends `304 Not Modified` without a body, and the client raises `honu.NotModified`. This works with `retrieve_database`, `retrieve_collection`, `retrieve_object`, `retrieve_metadata`, `retrieve_version`, and `retrieve_version_metadata`.

The tag can be a `honu.Scalar`, an unquoted string such as `"1.2"`, or `"*"`, which matches any item that exists. Pass a list to give several. A malformed or quoted string raises `honu.InvalidETag`. A missing item still raises `honu.NotFound`, whatever the tag is. See [Conditional requests](/architecture/api/#conditional-requests) for how the replica compares versions.

## Deleting and destroying

**Delete** keeps the history of an object. **Destroy** removes every version, and cannot be undone.

```python
client.delete_object("ducks", meta.object_id)

try:
    client.retrieve_object("ducks", meta.object_id)
except honu.Deleted as err:
    if err.tombstone is not None:
        print("deleted at", err.tombstone.modified)

client.destroy_object("ducks", meta.object_id)
client.close()
```

Retrieving a deleted object raises `honu.Deleted`, which is a kind of `honu.NotFound`, so catch `Deleted` first to tell them apart. Deleting an object that is already deleted raises `honu.NotFound`. Creating an object with the ID of a deleted one creates it again.
