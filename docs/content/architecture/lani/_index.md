---
title: Lani Encoding
weight: 30
---

Lani is the binary format that Honu uses to store object metadata and to send values to clients that accept `application/honu+lani`. This page specifies the format for developers who write a lani encoder or decoder in another language. To check an implementation, use the [golden test vectors](/architecture/lani/golden-vectors/): every hex example on this page is a file from that archive, named in the text before the example.

Honu uses its own format because lani encodes Honu's metadata smaller than msgpack, protobuf, and gob, and decodes it faster; see the [benchmarks](/architecture/lani/benchmarks/) for the measurements and how to reproduce them.

Lani has no field names, type tags, or schema in its bytes. Each type writes its fields in a fixed order, and a decoder must read them in the same order. The field order of every type is given below.

## Frames

A value that is sent or stored on its own is written as a frame: the size of the value's encoding in bytes, as a uvarint, followed by the encoding.

For example, `types/CountReply-full.bin` is a `CountReply` with a count of 1,000,000:

```text
03         frame size: 3 bytes
c0843d     count: 1000000 as a uvarint
```

The size lets a reader find the end of a value without decoding it, so values can be read one after another from a stream. A decoder must reject a frame whose encoding has bytes left over after the value is decoded, and a frame that ends before the value does.

Frames appear only at the top level. A struct inside another struct is not framed; it is written as a [nested struct](#nested-structs).

## Integers

Lani writes integers in three ways.

**uint8** values are one raw byte. Permissions, flags, and [enumerations](#enumerations) are uint8 values.

**uint32** and **uint64** values are uvarints, the unsigned varints of Protocol Buffers and Go's `encoding/binary`. A uvarint splits the number into groups of 7 bits, least significant group first, and writes each group in one byte. Every byte except the last has its high bit (`0x80`) set. Numbers below 128 take one byte, and the largest uint64 takes ten. For example, 300 is `0b10_0101100`, which is written as the groups `0101100` and `10`:

```text
ac 02      300: 0x2c | 0x80, then 0x02
```

| Vector | Value | Encoding |
| --- | --- | --- |
| `uint32-127` | 127 | `7f` |
| `uint32-128` | 128 | `8001` |
| `uint64-16384` | 16384 | `808001` |
| `uint32-max` | 4294967295 | `ffffffff0f` |
| `uint64-max` | 18446744073709551615 | `ffffffffffffffffff01` |

**int64** values are zig-zag varints, as in Protocol Buffers' `sint64` and Go's `binary.PutVarint`. Zig-zag maps signed numbers to unsigned ones so that small negative numbers stay small: 0 becomes 0, −1 becomes 1, 1 becomes 2, −2 becomes 3, and so on. In general, `n` becomes `(n << 1) ^ (n >> 63)` with an arithmetic shift. The result is written as a uvarint.

| Vector | Value | Encoding |
| --- | --- | --- |
| `int64-negative-one` | −1 | `01` |
| `int64-one` | 1 | `02` |
| `int64-negative-64` | −64 | `7f` |
| `int64-64` | 64 | `8001` |
| `int64-min` | −9223372036854775808 | `ffffffffffffffffff01` |
| `int64-max` | 9223372036854775807 | `feffffffffffffffff01` |

## Booleans

A boolean is one byte: `01` for true and `00` for false. A decoder must reject any other byte.

## Bytes and strings

A byte slice is its length as a uvarint followed by its bytes. A string is written the same way, as its UTF-8 bytes, so its length counts bytes rather than characters. In `primitives/string-utf8.bin`, the string `honu 🐢 lani` has 11 characters but 14 bytes:

```text
0e                             length: 14
686f6e75 20 f09f90a2 206c616e69  "honu", " ", the turtle, " lani"
```

An empty slice and a nil slice are both a length of `00`, so a decoder can't tell them apart; Honu decodes both as nil. An empty string is also `00`.

A list of strings is the number of strings as a uvarint, followed by each string. In `primitives/string_slice-empty-strings.bin`, the list `["honu", "", "lani"]` is:

```text
03             count: 3
04 686f6e75    "honu"
00             ""
04 6c616e69    "lani"
```

An empty list and a nil list are both a count of `00`, and both decode as nil.

## ULIDs and UUIDs

ULIDs and UUIDs are written as their 16 bytes, with no length. A ULID's bytes are most significant first, so its 48-bit timestamp comes first. A UUID's bytes are in the order of its string form. In `primitives/uuid-value.bin`, the UUID `f47ac10b-58cc-4372-a567-0e02b2c3d479` is:

```text
f47ac10b58cc4372a5670e02b2c3d479
```

The zero ULID and the nil UUID are 16 bytes of `00`.

## Times

A time is the number of nanoseconds since the Unix epoch, 1970-01-01T00:00:00Z, written as an int64 zig-zag varint. In `primitives/time-seconds.bin`, 2025-09-16T12:00:00Z is 1758024000000000000 nanoseconds:

```text
8080e4a9efe0e0e530
```

The rules for times:

- The zero time, which means "not set", is written as `00`. Because 0 is reserved for the zero time, the instant of the epoch itself can't be encoded. One nanosecond after the epoch is `02`.
- Only times that fit in an int64 of nanoseconds can be encoded: from 1677-09-21T00:12:43.145224192Z to 2262-04-11T23:47:16.854775807Z. An encoder must reject times outside that range.
- The time zone isn't encoded. A decoder returns the time in UTC.
- Times keep their full nanosecond precision.

## Nested structs

A struct inside another struct, or in a list, is written as a not-nil flag followed by the struct's fields. The flag is a boolean: `00` means the struct is nil and no fields follow, and `01` means the fields follow. There is no length, so a decoder must know the struct's type and read all of its fields.

The nested-struct vectors use a lamport `Scalar`, whose fields are a uint32 PID and a uint64 VID. In `primitives/nested-value.bin`, the scalar `8.12` is:

```text
01     not nil
08     PID: 8
0c     VID: 12
```

A nil scalar is `00` (`primitives/nested-nil.bin`). A scalar of zeros is not nil: it is `010000` (`primitives/nested-zero.bin`).

A list of structs is the number of items as a uvarint, followed by each item as a nested struct with its own not-nil flag. An empty list is `00` and decodes as nil.

## Other field types

**Enumerations** are written as their uint8 code. The codes are in the [enumerations](#enumerations) table.

**Regions** are written as the uvarint of their uint32 region code from the [region package](https://pkg.go.dev/go.rtnl.ai/x/region). A list of regions is the count as a uvarint followed by each region; an empty list decodes as nil. For example, `LKE_US_EAST_1A` is region 1840060, which is `bca770`.

**IP addresses** are written as a byte slice: four bytes for an IPv4 address or sixteen for an IPv6 address.

## Metadata types

The tables below list the fields of each type in the order that they are encoded. The JSON column gives the field's name in the REST API, which the golden vectors also use.

### Metadata

`Metadata` describes one version of an object.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | ObjectID | `oid` | ULID |
| 2 | CollectionID | `collection` | ULID |
| 3 | Version | `version` | nested [Version](#version) |
| 4 | Schema | `schema` | nested [SchemaVersion](#schemaversion) |
| 5 | MIME | `mime` | string |
| 6 | Owner | `owner` | ULID |
| 7 | Group | `group` | ULID |
| 8 | Permissions | `permissions` | uint8 |
| 9 | ACL | `acl` | list of nested [AccessControl](#accesscontrol) |
| 10 | WriteRegions | `write_regions` | list of regions |
| 11 | Publisher | `publisher` | nested [Publisher](#publisher) |
| 12 | Encryption | `encryption` | nested [Encryption](#encryption) |
| 13 | Compression | `compression` | nested [Compression](#compression) |
| 14 | Flags | `flags` | uint8 |
| 15 | Created | `created` | time |
| 16 | Modified | `modified` | time |

`types/Metadata-required.bin` is metadata with only its required fields set. The optional fields are still written: each nil struct is a `00` flag and each empty list is a `00` count.

```text
7d                                    frame size: 125 bytes
0197d1b2746b2d5184e8533d0d625c39      ObjectID
0197d1b130cd4bc712c8f30d09545817      CollectionID
01                                    Version: not nil
  08 01                                 Scalar: 8.1
  bca770                                Region: LKE_US_EAST_1A
  00                                    Parent: nil
  00                                    Tombstone: false
  00                                    Destroyed: false
  8080e4a9efe0e0e530                    Created: 2025-09-16T12:00:00Z
00                                    Schema: nil
10 6170706c69636174696f6e2f6a736f6e   MIME: "application/json"
0197d1af814158983691c579a078a249      Owner
0197d1afa66891e26815e470da260560      Group
34                                    Permissions: 0o64
00                                    ACL: empty
00                                    WriteRegions: empty
00                                    Publisher: nil
00                                    Encryption: nil
00                                    Compression: nil
01                                    Flags: 0x01
8080e4a9efe0e0e530                    Created: 2025-09-16T12:00:00Z
8080e4a9efe0e0e530                    Modified: 2025-09-16T12:00:00Z
```

### Version

A `Version` identifies one version of an object or a collection. Its scalar is written inline, without a not-nil flag, because a version always has one.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Scalar | `scalar` | [Scalar](#scalar), inline |
| 2 | Region | `region` | region |
| 3 | Parent | `parent` | nested [Scalar](#scalar) |
| 4 | Tombstone | `tombstone` | boolean |
| 5 | Destroyed | `destroyed` | boolean |
| 6 | Created | `created` | time |

`types/Version-full.bin` sets every field:

```text
13                    frame size: 19 bytes
08 0c                 Scalar: 8.12
bca770                Region: LKE_US_EAST_1A
01 08 0b              Parent: 8.11
01                    Tombstone: true
01                    Destroyed: true
aa94cf9a9acbd1f330    Created: 2025-10-31T17:21:32.123456789Z
```

### Scalar

A lamport `Scalar` is a version number. In JSON it is the string `PID.VID`, such as `"8.12"`.

| # | Field | Encoding |
| --- | --- | --- |
| 1 | PID | uint32 |
| 2 | VID | uint64 |

### SchemaVersion

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Name | `name` | string |
| 2 | Major | `major` | uint32 |
| 3 | Minor | `minor` | uint32 |
| 4 | Patch | `patch` | uint32 |

### AccessControl

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | ClientID | `client_id` | ULID |
| 2 | Permissions | `permissions` | uint8 |

### Publisher

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | PublisherID | `publisher_id` | ULID |
| 2 | ClientID | `client_id` | ULID |
| 3 | IPAddress | `ipaddr` | IP address |
| 4 | UserAgent | `user_agent` | string |

### Encryption

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | PublicKeyID | `public_key_id` | string |
| 2 | EncryptionKey | `encryption_key` | bytes |
| 3 | HMACSecret | `hmac_secret` | bytes |
| 4 | Signature | `signature` | bytes |
| 5 | SealingAlgorithm | `sealing_algorithm` | encryption algorithm |
| 6 | EncryptionAlgorithm | `encryption_algorithm` | encryption algorithm |
| 7 | SignatureAlgorithm | `signature_algorithm` | encryption algorithm |

Each algorithm field holds an algorithm for its role, or `PLAINTEXT` for none. See [Encryption algorithms](#encryption-algorithms) for the code ranges of the roles.

### Compression

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Algorithm | `algorithm` | compression algorithm |
| 2 | Level | `level` | int64 |

In `types/Compression-full.bin`, GZIP with a level of −1 is `020101`: the frame size 2, the algorithm code 1, and −1 as the zig-zag varint 1.

The level must be in the range of the algorithm, or the collection is rejected:

| Algorithm | Format | Levels |
| --- | --- | --- |
| `NONE` | no compression | 0 |
| `GZIP` | gzip (RFC 1952) | −2 to 9 |
| `COMPRESS` | LZW, as used by Unix `compress` | 0 |
| `DEFLATE` | raw DEFLATE (RFC 1951) | −2 to 9 |
| `BROTLI` | Brotli (RFC 7932) | 0 to 11 |
| `ZLIB` | DEFLATE with the zlib header and checksum (RFC 1950) | −2 to 9 |
| `ZSTD` | Zstandard (RFC 8878) | 0 to 22 |
| `LZ4` | LZ4 frame format | 0 to 9 |
| `SNAPPY` | Snappy | 0 |
| `XZ` | xz | 0 to 9 |

For `GZIP`, `ZLIB`, and `DEFLATE`, −2 is Huffman coding only, −1 is the default level, and 0 is no compression. For the other algorithms with levels, 0 is the default level. A level that is left out of the JSON is 0.

### Database

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | ID | `id` | ULID |
| 2 | Name | `name` | string |
| 3 | Version | `version` | nested [Version](#version) |
| 4 | Owner | `owner` | ULID |
| 5 | Group | `group` | ULID |
| 6 | Permissions | `permissions` | uint8 |
| 7 | ACL | `acl` | list of nested [AccessControl](#accesscontrol) |
| 8 | WriteRegions | `write_regions` | list of regions |
| 9 | Encryption | `encryption` | nested [Encryption](#encryption) |
| 10 | Compression | `compression` | nested [Compression](#compression) |
| 11 | Flags | `flags` | uint8 |
| 12 | Created | `created` | time |
| 13 | Modified | `modified` | time |

A database has the fields of a [Collection](#collection), in the same order, without the publisher, the schema, and the indexes. Its encryption and compression are the defaults for its new collections (see [Databases](/architecture/databases/#database-metadata)).

### Peer

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | PID | `pid` | uint32 |
| 2 | Name | `name` | string |
| 3 | Addresses | `addresses` | list of strings |
| 4 | Cluster | `cluster` | string |
| 5 | Network | `network` | string |
| 6 | Region | `region` | region |
| 7 | Version | `version` | nested [Version](#version) |
| 8 | Created | `created` | time |
| 9 | Modified | `modified` | time |

A peer is a replica of the network. Each address is a host and a port, such as `honu-a.example.com:3264` or `[2001:db8::1]:3264`. A peer may have no addresses. A peer has no encoded ID: its object ID is its PID as a big-endian integer in the last 4 of the 16 bytes, after zeros.

### Collection

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | ID | `id` | ULID |
| 2 | Name | `name` | string |
| 3 | Version | `version` | nested [Version](#version) |
| 4 | Owner | `owner` | ULID |
| 5 | Group | `group` | ULID |
| 6 | Permissions | `permissions` | uint8 |
| 7 | ACL | `acl` | list of nested [AccessControl](#accesscontrol) |
| 8 | WriteRegions | `write_regions` | list of regions |
| 9 | Publisher | `publisher` | nested [Publisher](#publisher) |
| 10 | Schema | `schema` | nested [SchemaVersion](#schemaversion) |
| 11 | Encryption | `encryption` | nested [Encryption](#encryption) |
| 12 | Compression | `compression` | nested [Compression](#compression) |
| 13 | Flags | `flags` | uint8 |
| 14 | Indexes | `indexes` | list of nested [Index](#index) |
| 15 | Created | `created` | time |
| 16 | Modified | `modified` | time |

The schema comes after the publisher in a collection, but before the MIME type in object metadata.

### Index

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | ID | `id` | ULID |
| 2 | Name | `name` | string |
| 3 | Type | `type` | index type |
| 4 | Field | `field` | nested [Field](#field) |
| 5 | Ref | `ref` | nested [Field](#field) |

### Field

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Name | `name` | string |
| 2 | Type | `type` | field type |
| 3 | Collection | `collection` | ULID |

In `types/Field-full.bin`, the ULID field `employer` is:

```text
1a                                  frame size: 26 bytes
08 656d706c6f796572                 Name: "employer"
03                                  Type: ULID
0197d1b130cd4bc712c8f30d09545817    Collection
```

### Enumerations

Each enumeration is a uint8 code in lani and a name in JSON.

| Code | Compression algorithm | Index type | Field type |
| ---: | --- | --- | --- |
| 0 | `NONE` | `UNKNOWN` | `UNKNOWN` |
| 1 | `GZIP` | `UNIQUE` | `STRING` |
| 2 | `COMPRESS` | `INDEX` | `BLOB` |
| 3 | `DEFLATE` | `FOREIGN_KEY` | `ULID` |
| 4 | `BROTLI` | `VECTOR` | `UUID` |
| 5 | `ZLIB` | `SEARCH` | `INT` |
| 6 | `ZSTD` | `BLOOM` | `UINT` |
| 7 | `LZ4` | | `FLOAT` |
| 8 | `SNAPPY` | | `TIME` |
| 9 | `XZ` | | `BOOL` |
| 10 | | | `VECTOR` |

#### Encryption algorithms

The code of an encryption algorithm is in the range of its role, so a reader can tell the role from the code: sealing algorithms are 1–100, encryption algorithms are 101–200, and signature algorithms are 201–255. `PLAINTEXT` (0) means no algorithm and is valid in every field. A collection is rejected if a field holds an algorithm of another role or a code that is not listed here.

| Code | Name | Role | Algorithm |
| ---: | --- | --- | --- |
| 0 | `PLAINTEXT` | any | none |
| 1 | `RSA_OAEP_SHA256` | sealing | RSA-OAEP with SHA-256 |
| 2 | `RSA_OAEP_SHA512` | sealing | RSA-OAEP with SHA-512 |
| 3 | `HPKE_X25519` | sealing | HPKE, DHKEM(X25519), HKDF-SHA256, AES-256-GCM |
| 4 | `HPKE_P256` | sealing | HPKE, DHKEM(P-256), HKDF-SHA256, AES-256-GCM |
| 5 | `HPKE_P384` | sealing | HPKE, DHKEM(P-384), HKDF-SHA384, AES-256-GCM |
| 6 | `HPKE_MLKEM768_X25519` | sealing | HPKE, hybrid ML-KEM-768 and X25519 (X-Wing), HKDF-SHA256, AES-256-GCM |
| 7 | `HPKE_MLKEM768_P256` | sealing | HPKE, hybrid ML-KEM-768 and P-256, HKDF-SHA256, AES-256-GCM |
| 8 | `HPKE_MLKEM1024_P384` | sealing | HPKE, hybrid ML-KEM-1024 and P-384, HKDF-SHA384, AES-256-GCM |
| 9 | `HPKE_MLKEM768` | sealing | HPKE, ML-KEM-768, HKDF-SHA256, AES-256-GCM |
| 10 | `HPKE_MLKEM1024` | sealing | HPKE, ML-KEM-1024, HKDF-SHA384, AES-256-GCM |
| 101 | `AES256_GCM` | encryption | AES-256 in GCM mode |
| 102 | `AES192_GCM` | encryption | AES-192 in GCM mode |
| 103 | `AES128_GCM` | encryption | AES-128 in GCM mode |
| 104 | `CHACHA20_POLY1305` | encryption | ChaCha20-Poly1305 (RFC 8439) |
| 105 | `XCHACHA20_POLY1305` | encryption | XChaCha20-Poly1305, with a 192-bit nonce |
| 201 | `HMAC_SHA256` | signature | HMAC with SHA-256 |
| 202 | `HMAC_SHA512` | signature | HMAC with SHA-512 |
| 203 | `ED25519` | signature | Ed25519 |
| 204 | `ECDSA_P256_SHA256` | signature | ECDSA on P-256 with SHA-256 |
| 205 | `ECDSA_P384_SHA384` | signature | ECDSA on P-384 with SHA-384 |
| 206 | `RSA_PSS_SHA256` | signature | RSA-PSS with SHA-256 |
| 207 | `ML_DSA_44` | signature | ML-DSA-44 (FIPS 204) |
| 208 | `ML_DSA_65` | signature | ML-DSA-65 (FIPS 204) |
| 209 | `ML_DSA_87` | signature | ML-DSA-87 (FIPS 204) |

## API types

These types are sent in request and reply bodies. A reply in lani is the frame of one value, sent with the content type `application/honu+lani`.

### Reply

`Reply` is the body of a reply that has no other content, such as an error.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Success | `success` | boolean |
| 2 | Error | `error` | string |
| 3 | ErrorDetail | `errors` | list of nested [DetailError](#detailerror) |

`types/Reply-required.bin` is a successful reply with no error:

```text
03     frame size: 3 bytes
01     Success: true
00     Error: ""
00     ErrorDetail: empty
```

### DetailError

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Field | `field` | string |
| 2 | Error | `error` | string |

`DetailError` describes one invalid field of a request: `Field` names the field, and `Error` says what is wrong with it. See [Error Replies](/architecture/errors/#invalid-requests).

### StatusReply

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Status | `status` | string |
| 2 | Uptime | `uptime` | string |
| 3 | Version | `version` | string |

### CountReply

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Count | `count` | uint64 |

### RestoreRequest

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Version | `version` | string, the version to restore in the form `PID.VID` |

### AuthenticateRequest

`AuthenticateRequest` is the body of a request for a token. It is sent to the authenticate routes as JSON, MessagePack, or lani.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Username | `username` | string |
| 2 | Password | `password` | string |

### AuthenticateReply

`AuthenticateReply` is the token issued to a user who authenticated, and the time that the token expires.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Token | `token` | string, the compact signed token |
| 2 | Expires | `expires` | time, the expiry in nanoseconds since the Unix epoch |

### User

`User` is an account that can authenticate with the replica. A password is never part of a user, neither in plaintext nor as a hash.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | ID | `id` | ULID |
| 2 | Username | `username` | string |
| 3 | Created | `created` | time |
| 4 | Modified | `modified` | time |

### CreateUserRequest

`CreateUserRequest` is the body of a request to create a user.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Username | `username` | string |
| 2 | Password | `password` | string |

### ChangePasswordRequest

`ChangePasswordRequest` is the body of a request to change a user's password.

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Password | `password` | string, the new password |

### StreamStatus

`StreamStatus` is the last frame of an [object stream](#object-streams).

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Code | `code` | uint32, an HTTP status code |
| 2 | Message | `message` | string |
| 3 | Count | `count` | uint64, the number of objects sent |

`types/StreamStatus-required.bin` is the status of a stream that sent three objects:

```text
04         frame size: 4 bytes
c801       Code: 200
00         Message: ""
03         Count: 3
```

## Stored objects

A stored object is one version of a document with its metadata, in the form that Honu stores it. The object routes send it in a frame when the client accepts `application/honu+lani`, and object streams send one in each object frame. A stored object is:

1. The storage version, a uint8. The current version is `01`. A decoder must reject versions it doesn't know.
2. The document, as a byte slice. A tombstone has no document, which is a length of `00`.
3. The metadata, as a nested [Metadata](#metadata).

`bodies/Object-document.bin` begins with the frame size, the storage version, and the document `{"name":"Honu"}`, followed by the metadata:

```text
c301                                  frame size: 195 bytes
01                                    storage version: 1
0f 7b226e616d65223a22486f6e75227d     document: {"name":"Honu"}
01                                    Metadata: not nil
  0197d1b2746b2d5184e8533d0d625c39      ObjectID
  ...                                   the rest of the metadata
```

Whether an object is deleted is recorded in its version, not in its document:

- A **tombstone** (`bodies/Object-tombstone.bin`) has no document, and its version has Tombstone set.
- A **destroy marker** (`bodies/Object-destroyed.bin`) is a tombstone whose version also has Destroyed set.
- An **empty document** (`bodies/Object-empty-document.bin`) is also a length of `00`, but its version isn't a tombstone, so the object isn't deleted.

## Object streams

Routes that list objects or versions reply with a stream. In lani (`application/honu+lani`), a stream is a series of frames, each preceded by a one-byte kind:

| Kind | Name | Frame |
| --- | --- | --- |
| `01` | FrameObject | a [stored object](#stored-objects) |
| `02` | FrameStatus | a [StreamStatus](#streamstatus) |

Every stream ends with exactly one status frame, and nothing follows it. Its code is 200 if every object was sent, or the HTTP status of the error that ended the stream early, so a client can tell a complete stream from one that was cut short. A client must treat these as errors:

- a stream that ends before its status frame, which was cut short
- bytes after the status frame
- a kind other than `01` or `02`

A stream with no objects is only its status frame. This is `bodies/ObjectStream-empty.bin`:

```text
02         kind: FrameStatus
04         frame size: 4 bytes
c801       Code: 200
00         Message: ""
00         Count: 0
```

`bodies/ObjectStream-error.bin` sent one object before an error ended it:

```text
01 c301 01...                kind: FrameObject, then a stored object frame of 195 bytes
02 19                        kind: FrameStatus, frame size: 25 bytes
f403                         Code: 500
15 696e7465726e616c20...     Message: "internal server error"
01                           Count: 1
```

In JSON (`application/json`), a stream is newline-delimited JSON: one `{"object": ...}` line for each object, with the metadata and the document in base64, and a `{"status": ...}` line at the end.

## Collection lists

The route that lists collections replies in lani with one frame for each [Collection](#collection), with no kind bytes and no status. A client reads frames until the end of the body. An empty list is an empty body (`bodies/CollectionList-empty.bin`). In JSON, the list is an array.
