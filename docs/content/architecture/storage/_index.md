---
title: Storage
weight: 10
---

The database engine manages the data as key/value pairs on disk such that the keys are ordered in byte-sort order for fast iteration. Generally speaking the engine uses an LSM-Tree (log structured merge tree) or similar structure for fast appends to the database and routine compaction and merging.

The layout of the `keys` and the data objects are important to understand.

![Byte Layout of Keys](figures/keylayout.svg "Byte Layout of Keys")

## Deleting and Destroying Objects

Every write to an object adds a version; earlier versions are kept. A **delete** writes a _tombstone_: a version with no data whose parent is the latest version. The object's history is kept, so an earlier version can be restored, and creating the object again writes the next version after the tombstone.

A **destroy** removes the object's whole version history and writes a single _destroy marker_ in its place, in one transaction. The marker is a tombstone that is also flagged as destroyed. It is the next version after the latest version, and the latest version is its parent. The marker is kept so that the destroy replicates: peers that still hold older versions see a newer version and drop them, and those versions cannot come back. Creating the object again writes the next version after the marker. Versions from before the destroy cannot be restored.

Lamport versions compare by version ID first, so a new version must always follow the latest version. If a recreated object started over at version 1, it would lose to the tombstone or marker under last-writer-wins.

**Concurrent destroy and update.** Suppose one replica destroys an object while another replica updates it. If the update wins last-writer-wins, the object survives, but the replica that destroyed it has already dropped its history. It holds only the versions from the update onward. Dropping a collection concurrently with a change to it has the same edge case. To avoid it, destroy objects in quorum or on the highest priority replica.

## Dropping Collections

Dropping a collection deletes its bucket, which holds its objects and the entries of its indexes, and deletes the earlier versions of its metadata. It writes a tombstone version of the metadata in their place so that the drop replicates. A replica that receives the tombstone deletes its own copy of the bucket. A replica that never had the collection stores the tombstone too, so that an older live version from a lagging replica cannot recreate the collection.

Creating a collection again with the same name writes the next version after the tombstone, and the new collection starts empty. A replica that still holds objects from the dropped collection can send them to the new collection during replication, and they reappear there. This is the accepted behavior of a drop followed by a create. To avoid it, either accept that the objects may reappear, or wait to recreate an object until the dropped collection is fully visible on every replica.

To guarantee that objects from a lagging replica never reappear, use the truncate operation instead of dropping the collection. Truncate writes a destroy marker for each object, so a recreated object is newer than any version that a lagging replica holds. Truncate is not implemented yet and is planned for a future version.

The tombstones of dropped collections are kept for now. How replicas remove them safely is being designed in sc-42330.
