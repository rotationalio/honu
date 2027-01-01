---
title: Docker Compose
weight: 1
---

This page runs a replica with [Docker Compose](https://docs.docker.com/compose/), which keeps its settings in one file. You need Docker with Compose, `openssl`, and `curl`.

## Set up a directory

Start in a `honu` directory that holds the certificates in `certs/`, as made by [Create certificates](/quickstart/deploy/#create-certificates). If you ran the quickstart, use its directory, and remove its replica first, since both use port 3264:

```bash
docker rm --force honu
```

The new replica has its own volume, so it does not have the quickstart's data.

Save the admin password in a file named `.env`, which Compose reads. Keep this file out of version control:

```bash
(umask 077; echo "HONU_AUTH_ADMIN_PASSWORD=$(openssl rand -hex 24)" > .env)
```

A variable that is set in your shell takes precedence over `.env`, so run `unset HONU_AUTH_ADMIN_PASSWORD` if you set it during the quickstart.

Save this as `compose.yaml`:

```yaml
name: honu

services:
  honu:
    image: rotationalio/honu:v0.9.1
    restart: unless-stopped
    ports:
      - "127.0.0.1:3264:3264"
    environment:
      HONU_PID: 1
      HONU_REGION: localhost
      HONU_DATA_DIR: /var/lib/honu
      HONU_TLS_CHAIN_PATH: /etc/honu/replica.pem
      HONU_AUTH_ADMIN_USERNAME: admin
      HONU_AUTH_ADMIN_PASSWORD: ${HONU_AUTH_ADMIN_PASSWORD:?set it in .env}
    volumes:
      - honu-data:/var/lib/honu
      - ./certs/replica.pem:/etc/honu/replica.pem:ro

volumes:
  honu-data:
```

Set `HONU_REGION` to where the server is, such as `gcp-us-east-1b`. To let other machines connect, change the port to `"3264:3264"` and use a certificate that names the server's address.

## Start the replica

```bash
docker compose up --detach
```

Check that it is running:

```bash
curl --cacert certs/ca.pem https://localhost:3264/v1/status
```

The reply has `"status":"ok"`. If it does not, `docker compose logs honu` shows why. Then [create a database](/quickstart/deploy/#create-a-database), using the password in `.env`.

## Operate the replica

| To | Run |
| -- | --- |
| Follow the logs | `docker compose logs --follow honu` |
| Stop and start | `docker compose stop`, `docker compose start` |
| Upgrade | Change the image tag, then `docker compose up --detach` |
| Remove the replica and keep its data | `docker compose down` |
| Remove the replica **and delete its data** | `docker compose down --volumes` |

[Backups](/deployment/backups/) describes how to back up a running replica. You can also stop the replica and archive its volume:

```bash
docker compose stop
docker run --rm --volume honu_honu-data:/data:ro --volume "$PWD:/backup" \
  debian:bookworm-slim tar czf /backup/honu-data.tar.gz -C /data .
docker compose start
```

The archive holds every database and the replica's signing keys, so store it as carefully as the replica itself.
