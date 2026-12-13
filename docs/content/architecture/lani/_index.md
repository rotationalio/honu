---
title: Lani Encoding
weight: 30
---

Lani is the binary format that Honu uses to store object metadata and to send values to clients that accept `application/honu+lani`. This page specifies the format for developers who write a lani encoder or decoder in another language. To check an implementation, use the [golden test vectors](#golden-test-vectors): every hex example on this page is a file from that archive, named in the text before the example.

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

### Compression

| # | Field | JSON | Encoding |
| --- | --- | --- | --- |
| 1 | Algorithm | `algorithm` | compression algorithm |
| 2 | Level | `level` | int64 |

In `types/Compression-full.bin`, GZIP with a level of −1 is `020101`: the frame size 2, the algorithm code 1, and −1 as the zig-zag varint 1.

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

| Code | Encryption algorithm | Compression algorithm | Index type | Field type |
| ---: | --- | --- | --- | --- |
| 0 | `PLAINTEXT` | `NONE` | `UNKNOWN` | `UNKNOWN` |
| 1 | `AES256_GCM` | `GZIP` | `UNIQUE` | `STRING` |
| 2 | `AES192_GCM` | `COMPRESS` | `INDEX` | `BLOB` |
| 3 | `AES128_GCM` | `DEFLATE` | `FOREIGN_KEY` | `ULID` |
| 4 | `HMAC_SHA256` | `BROTLI` | `VECTOR` | `UUID` |
| 5 | `RSA_OAEP_SHA512` | | `SEARCH` | `INT` |
| 6 | | | `BLOOM` | `UINT` |
| 7 | | | | `FLOAT` |
| 8 | | | | `TIME` |
| 9 | | | | `BOOL` |
| 10 | | | | `VECTOR` |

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

## Golden test vectors

The golden test vectors are a zip archive of encoded values, published at [https://honudb.dev/lani/golden.zip](/lani/golden.zip). Each file in the archive holds the encoding of one value, and a manifest describes the values in JSON. To test an implementation, decode each vector's file, compare the result with the value in the manifest, and check that encoding it again gives the same bytes.

### Layout

| Path | Contents |
| --- | --- |
| `manifest.json` | the manifest, which is always the first file in the archive |
| `primitives/` | the bare encoding of each primitive value, with no frame |
| `types/` | the frame of each metadata and API type |
| `bodies/` | complete response bodies: stored objects, object streams, and collection lists |

### Manifest

The manifest is an object with the format version of the vectors and a list of vectors, in the order that their files are stored in the archive:

```json
{
  "format": 1,
  "vectors": [
    {
      "name": "bytes-empty",
      "type": "bytes",
      "file": "primitives/bytes-empty.bin",
      "description": "an empty byte slice is a length of zero and decodes as nil",
      "value": "",
      "decoded": null
    }
  ]
}
```

Each vector has these fields:

| Field | Description |
| --- | --- |
| `name` | a unique name, which is also the name of its file |
| `type` | the type of the value: a primitive type, a type name such as `Metadata`, or a body type |
| `file` | the path of the file that holds the encoding |
| `description` | the case that the vector tests |
| `value` | the value that was encoded |
| `decoded` | present only when decoding the file gives a different value than `value`, such as an empty byte slice that decodes as null |

The `format` changes only when a reader of the vectors has to change to read them. New vectors can be added without changing it.

### Primitive values

The primitive types and how their values are written in JSON:

| Type | JSON value |
| --- | --- |
| `bytes` | a hex string; null for nil |
| `string` | a string |
| `string_slice` | an array of strings; null for nil |
| `bool` | true or false |
| `uint8`, `uint32` | a number |
| `uint64`, `int64` | a decimal string, because many JSON parsers read numbers as doubles, which can't hold every 64-bit integer |
| `ulid` | the 26-character ULID string |
| `uuid` | the lowercase UUID string |
| `time` | an RFC 3339 string with as many fractional digits as it needs; null for the zero time |
| `nested:Scalar` | a nested lamport [Scalar](#scalar), as the string `PID.VID`; null for nil |

### Type and body values

Values of the metadata and API types are written in the JSON of the REST API, so the rules differ from the primitive values: byte slices are base64, enumerations and regions are names, scalars are `PID.VID` strings, and an optional field that is empty is left out. Each type has a `-full` vector with every field set and, if it has optional fields, a `-required` vector with only its required fields set.

The body types are:

| Type | File | JSON value |
| --- | --- | --- |
| `Object` | a frame that holds a stored object | `{"metadata": ..., "data": ...}`, with the document in base64 |
| `ObjectStream` | a lani stream | an array of the lines of the JSON stream |
| `CollectionList` | a frame for each collection | an array of collections |

### Regenerating the vectors

The vectors are generated by the `pkg/lani/golden` package in the [Honu repository](https://github.com/rotationalio/honu). After you change a lani type or add a vector, regenerate the archive from the root of the repository:

```
go run ./cmd/lani golden -o docs/static/lani/golden.zip
```

The contents of the archive are deterministic: the same vectors always produce the same files, in the same order, with the same bytes. Only the modification times in the zip headers change, so the command leaves the archive alone if its contents haven't changed. A test fails if the checked-in archive is out of date, and other tests check that the server sends the bytes and JSON of the stream and list vectors.
