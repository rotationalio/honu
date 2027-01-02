---
title: Deployment
description: Running a replica with Docker Compose, on Kubernetes with Helm, or as a binary on Linux.
weight: -5
---

These pages describe how to run a HonuDB replica in production for long running applications. If you only want to try HonuDB, [Run HonuDB](/quickstart/deploy/) is quicker.

| Method | Use it when |
| ------ | ----------- |
| [Docker Compose](/deployment/docker-compose/) | You run containers on a single server. |
| [Kubernetes](/deployment/kubernetes/) | You run a Kubernetes cluster. This uses our Helm chart. |
| [Linux binary](/deployment/binary/) | You run services directly on Linux, without containers. |

To tell a replica about other replicas, see [Managing peers](/deployment/peers/).

## Before you deploy

- **Run one replica for each set of data.** Honu does not replicate yet, so two replicas do not share anything.
- **Use TLS.** Clients send passwords and tokens with their requests. [Create certificates](/quickstart/deploy/#create-certificates) that name the address your clients use.
- **Set a strong admin password before the first start.** The admin user is created only when the replica has no users, and Honu has no way to change a password yet. Every user can read, change, and drop every database.
- **Plan your backups.** Honu does not back itself up on a schedule. [Backups](/deployment/backups/) shows how to take one and restore it.
- **Read the [release notes](https://github.com/rotationalio/honu/releases) before you upgrade.** While Honu is in development, a new release may not read the data of an earlier one.

Every method configures the replica with the same [environment variables](/quickstart/deploy/#configuration).
