---
title: Managing Peers
weight: 5
---

Each replica keeps a list of _peers_: the replicas of the network, and the addresses to connect to them on. This page shows how to fill that list and what a replica puts in it about itself.

{{< callout type="warning" >}}
Honu does not replicate yet. A replica keeps its list of peers, but does not connect to them, and a change to one replica's list does not reach the others. This page says "will" for what happens once replication is available.
{{< /callout >}}

## Choose how to manage peers

There are three ways to manage the list.

| Method | Bootstrap file | Peers API | Suits |
| ------ | -------------- | --------- | ----- |
| [Bootstrap only](#bootstrap-only) | Yes | No | A fixed cluster |
| [Peers API only](#peers-api-only) | No | Yes | A cluster that a program or operator outside it resizes |
| [Mixed](#mixed) | For the core replicas | For the others | A stable core in several regions, with each region scaled up and down |

### Bootstrap only

Define every peer in the [bootstrap file](#the-bootstrap-file) and give the file to every replica. Nothing needs managing after the replicas start.

To add a replica, add it to the file, start it, and restart at least one of the others, which will replicate the new peer to the rest.

This is the most manual method, and it has two limits:

- A replica reads the file when it starts, and only adds peers that it has no record of. **Changing or removing an entry has no effect** on a replica that already stores that peer. A replica that moves records its own new address when it restarts.
- The file cannot delete a replica. To delete one, use the [peers API](#the-peers-api).

### Peers API only

Start the replicas without a bootstrap file, and add them through the [peers API](#the-peers-api) of at least one replica. The peers will then replicate to the rest. You control the cluster from outside it, which makes it easier to add and remove replicas while it runs.

### Mixed

Start a core cluster with a bootstrap file, so that its replicas know each other. Give them the lowest PIDs and do not retire them. Then add and remove other replicas through the peers API.

This suits a network with at least one core replica in each region, where you scale the number of replicas in each region up and down.

## What a replica records about itself

Each time it starts, a replica writes its own entry in the list, if the entry has changed. These settings make up the entry, along with `HONU_PID` and `HONU_REGION`:

| Variable | Sets |
| -------- | ---- |
| `HONU_NAME` | The name of the replica. The default is the hostname. |
| `HONU_ADVERTISE_ADDR` | The addresses that other replicas connect to it on, separated by commas. Each is a host or `host:port`, and the port defaults to 3264. |
| `HONU_CLUSTER` | The cluster the replica runs in, such as a Kubernetes cluster. Set the same name on replicas that can use each other's cluster addresses. |
| `HONU_NETWORK` | The private network the replica is on, such as a VPC. Set the same name on replicas that can use each other's private addresses. |

The settings are the only way to change this entry: the peers API cannot create, change, or delete the entry of the replica that serves the request.

### Addresses

Set `HONU_ADVERTISE_ADDR` when other replicas connect through a public name, a load balancer, or a port other than the one the replica listens on. List the most local address first:

```bash
HONU_ADVERTISE_ADDR=10.0.1.5:3264,honu-a.example.com:3264
```

If it is not set, the replica advertises the IP addresses of its network interfaces and its hostname, or only the address in `HONU_BIND_ADDR` if that names one IP address. It leaves out loopback and link-local addresses.

With TLS, a replica advertises only the addresses that its certificate names, configured or not, and logs a warning for the others. Put every address that you want to use in the certificate.

A replica with no usable address still starts, and logs a warning. Other replicas cannot connect to it, so they will not choose it to replicate with, though it can connect to them. This is the case for a replica behind NAT.

On Kubernetes, build the addresses from names that the pod is given. For example, in a StatefulSet with a headless service named `honu-headless`:

```yaml
env:
  - name: POD_NAME
    valueFrom: {fieldRef: {fieldPath: metadata.name}}
  - name: POD_NAMESPACE
    valueFrom: {fieldRef: {fieldPath: metadata.namespace}}
  - name: HONU_ADVERTISE_ADDR
    value: "$(POD_NAME).honu-headless.$(POD_NAMESPACE).svc.cluster.local:3264"
```

## The bootstrap file

Set `HONU_BOOTSTRAP_PEERS` to the path of a JSON file that lists peers:

```json
[
  {"pid": 1, "name": "honu-a", "addresses": ["honu-a.example.com:3264"], "region": "gcp-us-east-1b"},
  {"pid": 2, "name": "honu-b", "addresses": ["10.0.2.7", "honu-b.example.com"], "network": "reef-vpc"}
]
```

Each peer needs a `pid` and at least one address in `addresses`. `name`, `cluster`, `network`, and `region` are optional. The file can include the replica that reads it, which skips its own entry, so every replica can be given the same file.

- A peer that is not valid, or that repeats an earlier PID, is skipped. The replica logs a warning that names its position, such as `peers[1].addresses[0]`, and starts with the others.
- A file that cannot be read, is not a JSON list of peers, or has an unknown field or region stops the replica from starting.
- A read-only replica ignores the list.

An entry that a replica writes about itself will replace the entry from a bootstrap file when they replicate.

## The peers API

The routes are for an administrator. They need a [management token](/architecture/auth/), such as the one from [Create a database](/quickstart/deploy/#create-a-database):

| Route | Does | Success |
| ----- | ---- | ------- |
| `GET /v1/peers` | List the peers, including the replica itself | 200 |
| `POST /v1/peers` | Add a peer | 201 |
| `GET /v1/peers/{pid}` | Retrieve a peer | 200 |
| `PUT /v1/peers/{pid}` | Replace a peer. A field that you leave out is cleared. | 200 |
| `DELETE /v1/peers/{pid}` | Delete a peer | 204 |

Add a peer, then list them:

```bash
curl --cacert certs/ca.pem https://localhost:3264/v1/peers \
  --header "Authorization: Bearer $TOKEN" \
  --header "Content-Type: application/json" \
  --data '{"pid": 2, "name": "honu-b", "addresses": ["honu-b.example.com:3264"]}'

curl --cacert certs/ca.pem https://localhost:3264/v1/peers \
  --header "Authorization: Bearer $TOKEN"
```

A request to add a PID that exists, or to change or delete the entry of the replica that serves it, receives 409. Keep these in mind:

- **A running replica owns its entry.** You can change it through another replica, but the replica will write its settings back when it next restarts after receiving the change. Change its settings instead.
- **Shut a replica down before you delete it.** One that is still in use will add itself back when it next restarts after receiving the deletion.

Go programs can use the [Go client](/user-guide/go/peers/).
