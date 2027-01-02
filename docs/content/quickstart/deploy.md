---
title: Run HonuDB
weight: 1
---

This page starts one HonuDB replica in a container, with TLS and an admin user, and creates a database in it. You need [Docker](https://docs.docker.com/get-started/get-docker/), `openssl`, and `curl`.

Run the commands in one shell, starting in an empty directory:

```bash
mkdir -p honu/certs
cd honu
```

## Create certificates

The replica needs a certificate to serve TLS. If your organization issues certificates, use one of those, [in the format described below](#the-certificate-chain). Otherwise, these commands create a certificate authority (CA) of your own and a certificate for a replica on `localhost`:

```bash
# The certificate authority that your clients will trust
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -nodes -days 365 \
  -subj "/CN=Honu CA" \
  -addext "basicConstraints = critical, CA:TRUE" \
  -addext "keyUsage = critical, keyCertSign, cRLSign" \
  -keyout certs/ca.key -out certs/ca.pem

# The replica's key and certificate request
openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -pkeyopt ec_param_enc:named_curve -nodes \
  -subj "/CN=localhost" \
  -keyout certs/replica.key -out certs/replica.csr

# The replica's certificate, signed by the CA
printf '%s\n' \
  "basicConstraints = critical, CA:FALSE" \
  "keyUsage = critical, digitalSignature" \
  "extendedKeyUsage = serverAuth, clientAuth" \
  "subjectAltName = DNS:localhost, IP:127.0.0.1" > certs/replica.ext
openssl x509 -req -in certs/replica.csr -days 365 -sha256 \
  -CA certs/ca.pem -CAkey certs/ca.key -CAcreateserial \
  -extfile certs/replica.ext -out certs/replica.crt

# The certificate chain that the replica loads
cat certs/replica.crt certs/ca.pem certs/replica.key > certs/replica.pem
chmod 600 certs/ca.key certs/replica.key certs/replica.pem
```

To reach the replica by another name or address, add it to `subjectAltName`, such as `DNS:honu.example.com`. Keep `ca.key` somewhere safe and away from the replica, since anyone who has it can create certificates that your clients trust.

### The certificate chain

The replica loads one PEM file that holds its certificate, any intermediate CA certificates, the root CA certificate, and its private key, in that order. The certificate must allow both server and client authentication, because a replica also connects to other replicas.

## Start the replica

The replica creates the admin user the first time it starts. Choose its password, and save it somewhere safe, since you need it to connect:

```bash
export HONU_AUTH_ADMIN_USERNAME=admin
export HONU_AUTH_ADMIN_PASSWORD="$(openssl rand -hex 24)"
echo "$HONU_AUTH_ADMIN_PASSWORD"
```

Then start the replica:

```bash
docker run --detach --name honu --restart unless-stopped \
  --publish 127.0.0.1:3264:3264 \
  --volume honu-data:/var/lib/honu \
  --volume "$PWD/certs/replica.pem:/etc/honu/replica.pem:ro" \
  --env HONU_PID=1 \
  --env HONU_REGION=localhost \
  --env HONU_DATA_DIR=/var/lib/honu \
  --env HONU_TLS_CHAIN_PATH=/etc/honu/replica.pem \
  --env HONU_AUTH_ADMIN_USERNAME \
  --env HONU_AUTH_ADMIN_PASSWORD \
  rotationalio/honu:v0.9.1
```

This publishes the replica only to the machine it runs on. To let other machines connect, publish the port as `3264:3264` instead, and make a certificate that names the address they use.

Check that the replica is running:

```bash
curl --cacert certs/ca.pem https://localhost:3264/v1/status
```

The reply has `"status":"ok"` and the version of the replica. The replica takes a moment to start, so try again if the connection fails. If it still does, `docker logs honu` shows why.

## Create a database

A database holds your collections, and a new replica has none. Exchange the admin's username and password for a token, then create a database called `reef`:

```bash
TOKEN=$(curl --silent --cacert certs/ca.pem https://localhost:3264/v1/authenticate \
  --header "Content-Type: application/json" \
  --data "{\"username\": \"$HONU_AUTH_ADMIN_USERNAME\", \"password\": \"$HONU_AUTH_ADMIN_PASSWORD\"}" \
  | sed -E 's/.*"token":"([^"]+)".*/\1/')

curl --cacert certs/ca.pem https://localhost:3264/v1/db \
  --header "Authorization: Bearer $TOKEN" \
  --header "Content-Type: application/json" \
  --data '{"name": "reef"}'
```

The reply describes the new database. A program connects to it with a DSN like this one, where `<password>` is the admin password and `tlscacert` is the full path of `ca.pem`:

```text
honu://admin:<password>@localhost:3264/reef?tlsmode=verify&tlscacert=/path/to/honu/certs/ca.pem
```

[Connecting to Honu](/user-guide/connecting/) explains the parts of a DSN.

## Configuration

The replica is configured with environment variables. These are the ones that this page uses, and `HONU_TLS_VERIFY_CLIENTS`:

| Variable | Sets |
| -------- | ---- |
| `HONU_PID` | A number, not 0, that is different for each replica. Required. |
| `HONU_REGION` | The region that the replica runs in, such as `gcp-us-east-1b`, or `localhost`. Required. |
| `HONU_DATA_DIR` | The directory that holds the databases. Required. |
| `HONU_TLS_CHAIN_PATH` | The certificate chain. Without it, the replica serves in cleartext. |
| `HONU_TLS_VERIFY_CLIENTS` | If `true`, clients must also present a certificate from the same CA (mutual TLS). |
| `HONU_AUTH_ADMIN_USERNAME`, `HONU_AUTH_ADMIN_PASSWORD` | The admin user, created only when the replica has no users. The password must be at least 8 characters. Changing these settings later changes nothing; use the [user routes](/architecture/api/#users) instead. |

To list every setting, run `docker run --rm rotationalio/honu:v0.9.1 honudb config`.

## Looking after the replica

- **Data** is in the `honu-data` volume, and survives removing the container. See [Backups](/deployment/backups/) to back it up.
- **Upgrades** can change how data is stored while Honu is in beta, without converting what you have. Read the [release notes](https://github.com/rotationalio/honu/releases) first.
- **Removing it:** `docker rm --force honu` removes the replica. `docker volume rm honu-data` then deletes its databases, which cannot be undone.
