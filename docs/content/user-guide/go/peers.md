---
title: Peers
weight: 6
---

Administrators can manage a replica's [list of peers](/deployment/peers/) with these methods, which work whether or not the client's DSN names a database:

| Method | Does |
| ------ | ---- |
| `ListPeers(ctx)` | Lists the peers, including the replica itself, in PID order. |
| `CreatePeer(ctx, peer)` | Adds a peer; 409 if the PID exists. |
| `RetrievePeer(ctx, pid, opts...)` | Retrieves a peer, optionally only if it has changed (see [Conditional retrieves](/user-guide/go/objects/#conditional-retrieves)). |
| `UpdatePeer(ctx, peer)` | Replaces the peer that has the PID of the argument. |
| `DeletePeer(ctx, pid)` | Deletes a peer. |

Creating, updating, or deleting the entry of the replica that the client is connected to returns a 409.

For example, add a replica and then change its addresses:

```go
admin, err := client.New("honu://honu.example.com?tlsmode=verify")
if err != nil {
	return err
}

peer, err := admin.CreatePeer(ctx, &metadata.Peer{
	PID:       2,
	Name:      "honu-b",
	Addresses: metadata.AddressList{"honu-b.example.com:3264"},
})
if err != nil {
	return err
}

peer.Addresses = metadata.AddressList{"10.0.2.7:3264", "honu-b.example.com:3264"}
peer, err = admin.UpdatePeer(ctx, peer)
```
