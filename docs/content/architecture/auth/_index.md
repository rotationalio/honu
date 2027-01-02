---
title: Authentication
weight: 26
---

Every route of the API except the status route, the health probes, and the two authenticate routes requires a token. A client exchanges a username and password for a token, and sends the token with each request. This page describes how the replica stores the users and keys, how it issues and verifies tokens, and which token a route accepts. The [API](/architecture/api/) page describes the routes, and [Connecting to Honu](/user-guide/connecting/#authentication) describes how the clients use credentials.

## Users

Users are stored in the `users` collection of the `honu` system database. A user record holds the username and an argon2id hash of the password in the PHC string format, such as `$argon2id$v=19$m=65536,t=3,p=4$...`. The plaintext password is never stored. The cost parameters are part of each hash, so they can be raised later without invalidating the hashes that already exist.

When a replica boots and the users collection is empty, it creates the admin user from its configuration, with `HONU_AUTH_ADMIN_USERNAME` and `HONU_AUTH_ADMIN_PASSWORD`. The admin user always has the same fixed ID, so replicas that boot at the same time write the same user record rather than two admin users. A replica that has to create the admin does not start if the username or password breaks the rules below.

An administrator adds users, deletes them, and changes their passwords with the [user routes](/architecture/api/#users). A new username or password must follow these rules:

- A username is 3 to 64 ASCII letters, digits, and the characters `.`, `_`, `-`, and `@`, and it starts with a letter or digit. It cannot be a ULID, so that a route can name a user by ID or by username.
- A password is at least 8 characters and at most 1024 bytes.

Deleting a user writes a tombstone, which does not keep the password hash. Earlier versions of the record still hold their hashes. The username can then be given to a new user. The last user cannot be deleted.

No two users on a replica can have the same username. The `users` collection has a UNIQUE [index](/architecture/storage/indexes/) on the username: a user with a taken username is rejected, and authentication uses the index to find the user. Usernames are compared byte for byte, so `ada` and `Ada` are different users.

Replicas that are apart can still each create a user with the same username. [Replication](/architecture/databases/#replication) is not built yet; when it delivers both users to a replica, the replica's index is designed to give the username to the user with the later version.

## Signing keys

Each replica signs its tokens with its own [`ML-DSA-44`](https://quantumsequrity.com/blog/ml-dsa-44-deep-dive) signing key. A signing key record in the `signing` collection of the `honu` system database holds the key's ID, the replica that created it, its algorithm, its public key, and its `NotBefore` and `NotAfter` times. The collection also indexes the keys by replica and expiry, so a replica finds its current key without reading every key. The 32-byte private seed is written to a file in the replica's data directory with mode `0600`, and it is never replicated. Other replicas use only the public key to verify the tokens of the replica that created it.

A replica with no valid key creates one that is valid immediately. Before its current key comes within `HONU_AUTH_KEY_LEAD_TIME` of expiring, the replica creates the next key, valid from the expiry of the current key, so that the new record replicates before it is needed. Keys last `HONU_AUTH_KEY_LIFETIME`, which defaults to 16 days.

## Tokens

A token is a JWS compact token, `base64url(header).base64url(claims).base64url(signature)`, so standard tools can decode it. Its header is always `{"alg":"ML-DSA-44","typ":"JWT","kid":"<key id>"}`. A verifier rejects any other algorithm, and it takes the algorithm from the key record, never from the header.

The claims are:

| Claim | Meaning |
|---|---|
| `sub` | The ID of the user |
| `iss` | The replica that issued the token |
| `aud` | The database the token is for, or `honu` for a management token |
| `iat` | When the token was issued |
| `nbf` | The earliest time the token is valid |
| `exp` | When the token expires |

A token lasts `HONU_AUTH_TOKEN_LIFETIME`, which defaults to one hour. Verification allows one minute of clock skew. A token is rejected if its signature does not verify, its key is unknown, its time is outside its validity, or its user no longer exists. A user that is deleted therefore loses access as soon as the deletion replicates, not when the token expires.

## Authenticate

Both authenticate routes take a username and password in the request body, and return a signed token and its expiry:

- `POST /v1/authenticate` returns a management token, which has `aud` set to `honu`.
- `POST /v1/db/{db}/authenticate` returns a database token, whose `aud` is the canonical name of `{db}`.

A wrong password, an unknown user, and an unknown database all receive the same 401, so a caller cannot find out which database names exist. Hashing or verifying a password uses a lot of memory and time, so the number that run at once is limited to the number of CPUs.

## Which token a route accepts

A request without a valid token receives 401 with a `WWW-Authenticate: Bearer` header. A valid token with the wrong audience receives 403.

| Routes | Token that is accepted |
|---|---|
| `GET /v1/db`, `POST /v1/db`, `DELETE /v1/db/{db}` | Management token |
| `/v1/peers` and `/v1/peers/{pid}` | Management token |
| `/v1/users` and every route under it | Management token |
| `GET /v1/db/{db}` | Management token, or a token for `{db}` |
| Every route under `/v1/db/{db}/` | Token for `{db}`. A management token is refused. |

A database token therefore cannot be used on another database or on the database management routes.

## Access log

The access log of an authenticated request has a `user` field with the ID of the token's user, so that the requests of each user can be found. Requests without a valid token have no user.

## Limits

- Permissions are not enforced. A token lets its user use every route for its audience, and the owner, group, and permission fields of the metadata are not checked yet. Any user can therefore manage every user, including changing another user's password.
- Changing a password does not revoke tokens. A token that was issued before the change is accepted until it expires. Deleting the user does end its access.
- The last user is protected on one replica only. Replicas that are apart could each delete a different user, which would leave no users once they replicate. The admin is not created again, because deleted users still count as records.
- Replicas do not authenticate each other yet. Replication routes are not part of this version, and the transport will decide how peers are authenticated.
- Credentials are sent as part of the request. Use TLS to protect them in transit; see [the client's credentials and TLS](/user-guide/connecting/#credentials-and-tls).
