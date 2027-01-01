---
title: Databases
weight: 1
---

A replica holds [databases](/architecture/databases/), each database holds collections, and each collection holds [objects](/user-guide/python/objects/). This page creates a database, then a collection in it.

A new replica has no databases. Any client can list, create, retrieve, and drop databases, whether or not its DSN names one. To work with collections, the DSN has to name their database. The examples on this page use two clients:

```python
import dataclasses

import honu

admin = honu.Client("honu://admin:correct%20horse@honu.example.com?tlsmode=verify")
client = honu.Client("honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify")
```

With `honu.AsyncClient`, await the methods on this page.

## Managing databases

Create a database before the first use of the client that names it:

```python
reef = admin.create_database("reef")
print(reef.id, reef.version.scalar)

reef = admin.retrieve_database("reef")

for database in admin.list_databases():
    print(database.name)
```

`create_database` takes a name, or a `honu.Database` with more metadata. Creating a database that exists raises `honu.AlreadyExists`, and retrieving or dropping one that does not exist raises `honu.NotFound`.

## Names

Database, collection, and index names contain letters, digits, underscores, and dashes, and cannot start with a digit or a dash. They are not case sensitive: the replica stores them in lowercase, so `Reef` and `reef` name the same database. The name `honu` is reserved for the replica's system database. A DSN that names an invalid database raises `honu.InvalidDSN`.

## Managing collections

A collection has a unique name, and an ID that the replica assigns. Methods that work on a collection accept either.

```python
ducks = client.create_collection("ducks")
print(ducks.id, ducks.version.scalar)

# Retrieve a collection by its name or its ID
ducks = client.retrieve_collection("ducks")

for collection in client.list_collections():
    print(collection.name)
```

`create_collection` takes a name, or a `honu.Collection` with more metadata. Creating a collection that exists raises `honu.AlreadyExists`, and a collection that does not exist raises `honu.NotFound`.

## Updating a collection

An update replaces every field of the collection's metadata except its indexes. Collections are frozen dataclasses, so copy a retrieved one with the fields you want to change:

```python
ducks = client.retrieve_collection("ducks")
ducks = client.update_collection(dataclasses.replace(ducks, permissions=6))
```

The name of a collection cannot be changed.

## Dropping collections and databases

Dropping a collection removes its objects, their history, and its indexes. Dropping a database removes all of its collections. Neither can be undone.

```python
client.delete_collection("ducks")
admin.drop_database("reef")

client.close()
admin.close()
```
