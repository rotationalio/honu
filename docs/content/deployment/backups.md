---
title: Backups
description: Take a backup while the replica serves requests, and restore it.
weight: 4
---

A replica can send you a backup of its data while it keeps serving reads and writes, and `honudb restore` turns that backup into a replica again. Honu does not take backups on a schedule, so run the request from a scheduler such as cron, and keep the files somewhere other than the server.

{{< callout type="warning" >}}
Version 0.9.1 and earlier do not have the backup route or `honudb restore`. With those versions, stop the replica and copy its data directory instead.
{{< /callout >}}

## Take a backup

A backup needs the token of an admin user of the replica. From the directory that holds the certificates, get a token, then download the backup:

```bash
TOKEN=$(curl --silent --cacert certs/ca.pem https://localhost:3264/v1/authenticate \
  --header "Content-Type: application/json" \
  --data "{\"username\": \"admin\", \"password\": \"$HONU_AUTH_ADMIN_PASSWORD\"}" \
  | sed -E 's/.*"token":"([^"]+)".*/\1/')

(umask 077; curl --fail --cacert certs/ca.pem https://localhost:3264/v1/backup \
  --header "Authorization: Bearer $TOKEN" \
  --output honu-backup.tar.gz)
```

If `curl` fails, delete the file: it may hold only part of a backup.

The Go client has a `Backup` method that writes the same archive to any `io.Writer`.

The archive holds users and their password hashes along with your data, so protect it as carefully as the replica. It does not hold the keys that sign tokens, and a restored replica creates a new one.

### Choose what to back up

Add parameters to the URL, such as `/v1/backup?db=reef&history=none`:

| Parameter | Value | The backup holds |
| --------- | ----- | ---------------- |
| `db` | A database name | Only that database, without the replica's users |
| `history` | `full` (default) | Every version of every object |
| | `none` | Only the latest version of each object, including deletions |
| | `restart` | The latest version of each object, renumbered as version 1, without deleted objects |

A `full` backup copies the database files as they are, including space that deletes have freed, so destroyed or dropped data may still be readable in it. Use `history=none` if the backup must not hold that data.

Use `restart` only to start over with a new replica or cluster. Never restore such a backup next to replicas that still hold the original data: their versions are newer than the restarted ones, and they still record the deletions that the backup leaves out.

### Limits

Only one backup runs at a time, until everyone who asked for it has downloaded it. A second request with the same parameters shares the running backup. A request with different parameters receives a 429, so try it again later.

| Variable | Default | Sets |
| -------- | ------- | ---- |
| `HONU_BACKUP_TIMEOUT` | `1h` | The longest that a backup can take, including its download |
| `HONU_BACKUP_REJECT_CONCURRENT` | `false` | If `true`, a second request receives a 429 instead of sharing the backup |
| `HONU_STORE_INITIAL_MMAP_SIZE` | `0` | The size in bytes of the memory map of each database, see below |

A client that stops reading for longer than `HONU_WRITE_TIMEOUT` is cut off.

Before sending a backup, the replica copies its databases into the data directory. Keep at least as much free space there as the databases use, and more for `history=none` or `restart`, which make a second copy of one database at a time.

Creating and dropping databases waits while the databases are copied. Writes continue, except that a write that makes a database outgrow its memory map waits for the copy of that database, and so do reads that arrive after it. For large, busy databases, set `HONU_STORE_INITIAL_MMAP_SIZE` to more than the size that you expect the largest database to reach. It reserves address space, not memory.

## Restore a backup

Stop the replica, then run `honudb restore` with the same [environment variables](/quickstart/deploy/#configuration) as the replica:

```bash
honudb restore honu-backup.tar.gz
```

The source is a file, an `http` or `https` URL, such as a presigned URL of object storage, or `-` for standard input.

What you can restore into depends on the backup:

- **A backup of the whole replica** goes into a data directory with no databases, so restore it before a new replica first starts. The users and passwords come from the backup.
- **A backup of one database** is added to a replica. The restore fails if the replica already has a database with that name.

A backup that is damaged or incomplete is not restored. If a restore is interrupted while it is putting files in place, the replica does not start until you run the restore again.

| Flag | Effect |
| ---- | ------ |
| `--if-empty` | Succeed without reading the source if the data directory already holds a replica |
| `--timeout` | The longest that the restore can take, 10 minutes by default |

### With Docker Compose

In the [Compose directory](/deployment/docker-compose/) of a new server, with the backup beside `compose.yaml` and the image set to a release that has `honudb restore`, restore before you start the replica:

```bash
docker compose run --rm --volume "$PWD:/backup:ro" honu \
  honudb restore /backup/honu-backup.tar.gz
docker compose up --detach
```

### With the Linux binary

Run the restore as the `honu` user, so that the replica can read the files. Do this after [setting up the server](/deployment/binary/#set-up-the-server) and before starting the replica, with the backup in a place that `honu` can read:

```bash
sudo -u honu env HONU_PID=1 HONU_REGION=localhost HONU_DATA_DIR=/var/lib/honu \
  honudb restore /tmp/honu-backup.tar.gz
```

Use the replica's own `HONU_PID` and `HONU_REGION`.
