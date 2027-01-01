---
title: Linux Binary
weight: 3
---

This page installs the `honudb` program on a Linux server and keeps it running with [supervisord](https://supervisord.org/). Current Linux distributions no longer use Upstart, so this page does not cover it.

Run the commands as `root`. You need `curl`, and a certificate chain for the server in `replica.pem`, made as described in [Create certificates](/quickstart/deploy/#create-certificates).

## Get the binary

Download it for x86-64 (`amd64`), or build it for another processor.

### Download

```bash
curl -fsSLO https://github.com/rotationalio/honu/releases/download/v0.9.0/honu_0.9.0_linux_amd64.tar.gz
curl -fsSLO https://github.com/rotationalio/honu/releases/download/v0.9.0/honu_0.9.0_checksums.txt
sha256sum --check --ignore-missing honu_0.9.0_checksums.txt
tar xzf honu_0.9.0_linux_amd64.tar.gz
install -m 755 honu_0.9.0_linux_amd64/honudb /usr/local/bin/honudb
```

### Build

Releases have no Linux binary for ARM. To build one, install [Go](https://go.dev/doc/install) 1.27 or later, then run:

```bash
CGO_ENABLED=0 GOBIN=/usr/local/bin go install go.rtnl.ai/honu/cmd/honudb@v0.9.0
```

## Set up the server

Create a user that runs the replica, a directory for its data, and a place for its certificate:

```bash
useradd --system --no-create-home --shell /usr/sbin/nologin honu
install -d -o honu -g honu -m 700 /var/lib/honu
install -d -m 755 /etc/honu
install -o honu -g honu -m 600 replica.pem /etc/honu/replica.pem
```

## Run it with supervisord

Install supervisord from your distribution, such as with `apt-get install supervisor` on Debian and Ubuntu.

Choose the admin password and save it somewhere safe:

```bash
export HONU_AUTH_ADMIN_PASSWORD="$(openssl rand -hex 24)"
echo "$HONU_AUTH_ADMIN_PASSWORD"
```

Write the configuration of the program. The file holds the password, so only `root` can read it:

```bash
(umask 077; cat > /etc/supervisor/conf.d/honu.conf <<CONF
[program:honu]
command=/usr/local/bin/honudb serve
user=honu
directory=/var/lib/honu
environment=HONU_PID="1",HONU_REGION="localhost",HONU_DATA_DIR="/var/lib/honu",HONU_TLS_CHAIN_PATH="/etc/honu/replica.pem",HONU_AUTH_ADMIN_USERNAME="admin",HONU_AUTH_ADMIN_PASSWORD="$HONU_AUTH_ADMIN_PASSWORD"
autorestart=true
stopwaitsecs=40
redirect_stderr=true
stdout_logfile=/var/log/supervisor/honu.log
CONF
)
```

Set `HONU_REGION` in the file to where the server is, such as `gcp-us-east-1b`. On other distributions, the directory for these files may differ, such as `/etc/supervisord.d/` with files that end in `.ini`.

`stopwaitsecs` gives the replica time to finish its requests and close its databases before supervisord kills it.

Start supervisord if it is not running, then load the program:

```bash
supervisorctl reread
supervisorctl update
supervisorctl status honu
```

## Check and operate the replica

```bash
curl --cacert ca.pem https://localhost:3264/v1/status
```

Here `ca.pem` is the certificate authority of your certificate. The reply has `"status":"ok"`. If it does not, read `/var/log/supervisor/honu.log`. Then [create a database](/quickstart/deploy/#create-a-database).

The replica listens on port 3264 on every interface, so limit who can reach it with your firewall, or set `HONU_BIND_ADDR`, such as `127.0.0.1:3264`.

- **Stop and start:** `supervisorctl stop honu`, `supervisorctl start honu`
- **Upgrade:** stop the replica, back up `/var/lib/honu`, install the new binary, and start it.
