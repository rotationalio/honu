---
title: How the TRISA Global Directory Service Uses Honu
type: blog
date: 2025-09-16
tags:
  - Case Study
  - Informational
---

The Global Directory Service (GDS), also called the Global VASP Directory, is the directory and certificate authority behind the [TRISA](https://travelrule.io) protocol. For five years, its data has been stored and replicated by trtl, a forerunner of Honu. This post describes what the GDS does, how trtl keeps a consistent copy of its records on every replica, and the plan to move the GDS to HonuDB.

<!--more-->

## What the GDS does

TRISA, the Travel Rule Information Sharing Alliance, is an open, secure, and decentralized protocol for complying with the cryptocurrency Travel Rule. The Travel Rule requires Virtual Asset Service Providers (VASPs), also called Crypto-Asset Service Providers (CASPs), to exchange information about the sender and recipient of a transfer. Before two VASPs share that information, each needs to know that the other is who it claims to be.

The GDS answers that question by providing Public Key Infrastructure (PKI). A VASP registers with the directory, the TRISA community verifies it, and the TRISA certificate authority issues it a certificate. When two VASPs connect, they use those certificates to authenticate each other and to encrypt the information they exchange. The directory also lets a VASP look up another VASP's TRISA endpoint and public details. The GDS runs two networks: the production directory at [trisa.directory](https://trisa.directory) and a test network at [testnet.directory](https://testnet.directory).

Because VASPs around the world depend on these lookups to complete transfers, the directory's records have to be available from more than one place, and every copy has to converge on the same data.

## trtl: the forerunner of Honu

The GDS keeps its data in trtl, a replicated key/value service that is part of the [GDS source code](https://github.com/trisacrypto/directory). trtl was the early prototype and testing platform for Honu: it was where Honu's versioned storage and anti-entropy replication were first built and proven, and the GDS has been running on it successfully for five years.

Each trtl replica stores its data in an early release of Honu (v0.4), which records the version of every object: which replica wrote it, in which region, and which version it replaced. When replicas disagree, trtl uses that version history to decide which copy of an object is newest.

These collections of GDS records are replicated between the trtl replicas:

- VASP registrations
- Certificate requests and issued certificates
- Organizations and their announcements
- The list of trtl peers itself

## Replication with anti-entropy

The trtl replicas stay in sync with bilateral anti-entropy. About once a minute, with some random jitter so that the traffic is not bursty, each replica picks another replica at random and the two compare the versions of their objects. Each side sends the other any object for which it has a newer version, so a single exchange repairs both replicas. Over repeated exchanges, every update reaches every replica, without a central coordinator and without blocking writes while the update spreads.

Replicas authenticate each other with mutual TLS, so only members of the trtl network can exchange data. Each replica also reports Prometheus metrics for every synchronization, such as the number of objects sent and repaired, labeled with the replica's name and region, and can back up its Honu database on a schedule.

trtl picks its synchronization partners uniformly at random. It does not yet use the bandit-based peer selection described in [Anti-Entropy Bandits](/posts/2025-04-07-anti-entropy-bandits/), which is one of the improvements HonuDB brings.

## Running the GDS in production

Our 2022 paper, [Bilateral Anti-Entropy for Eventual Consistency](https://dl.acm.org/doi/10.1145/3517209.3524083) (Bilbro, Bengfort, and Keleher, PaPoC '22), describes the GDS in production and what running it taught us. At the time, trtl ran as stateful sets in three Kubernetes clusters on Google Kubernetes Engine, in the United States, Germany, and Singapore. Every replica could synchronize with every other replica, and every replica stored every object.

**A small store with a large footprint.** Most geo-replicated databases are built to scale to many nodes for throughput. The GDS needs the opposite: a small amount of data, kept close to VASPs around the world so that lookups are fast. The goal is a primary and a secondary replica, in separate availability zones, in every region the GDS serves.

**A read-heavy workload.** Writes are rare: a VASP registers, its certificates are reissued periodically, and its record is occasionally updated. Reads are constant, from polling, automated checks, searches, and the lookups that happen during each transfer. A stale read is tolerable, because a client can retry the lookup, but a conflicting write has to be repaired quickly, because it could cause a compliance failure. The anti-entropy interval is tuned so that the expected duration of a stale read is shorter than the time a client waits before retrying, for example 30 seconds.

**Detecting conflicts.** trtl tracks two kinds of conflict as a measure of consistency. A stomp happens when two replicas hold different values at the same version of an object, because both accepted a write before synchronizing; the replica with precedence wins, and the GDS keeps its highest-precedence replicas in North America, where its administrators are, so that their writes take priority. A skip happens when a replica jumps more than one version ahead during a repair, meaning it missed an intermediate version.

**Keeping replication affordable.** Network traffic between regions is the main variable cost of a geo-replicated store. trtl sends only version metadata in the first phase of each anti-entropy session and sends object data only for the objects that need repair. It also samples objects, so that recently modified objects, which are the most likely to need synchronizing, are checked most often. The paper reports that the GDS cost several hundred dollars a month to operate, rather than the several thousand that alternative geo-replicated data stores would have cost.

## From trtl to HonuDB

The HonuDB project is growing the building blocks that trtl proved out into a full database for AI workloads, with collections, datasets, provenance, and access controls, as described in [Introducing HonuDB](/posts/2025-02-27-introducing-honudb/). When HonuDB v1 is released, the GDS will switch over to Honu, and HonuDB will replace trtl as the directory's replicated store.

Five years of the GDS in production show the core idea working: versioned objects and anti-entropy replication keep a globally distributed directory consistent. HonuDB v1 carries that idea forward.
