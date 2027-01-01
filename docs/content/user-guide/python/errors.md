---
title: Errors
weight: 5
---

Every exception that the client raises is a subclass of `honu.HonuError`. Catch it to handle any error from the client, or catch a subclass to handle one kind:

```python
import honu

try:
    with honu.Client("honu://admin:correct%20horse@honu.example.com/reef?tlsmode=verify") as client:
        client.retrieve_collection("ducks")
except honu.NotFound:
    print("there is no such database or collection")
except honu.APIError as err:
    print("the replica refused the request:", err.status_code, err.message)
except honu.HonuError as err:
    print("the request failed:", err)
```

Some exceptions are also subclasses of built-in ones, so existing `except` clauses catch them: configuration and name errors are `ValueError`s, and not found errors are `LookupError`s.

## Errors from the replica

A reply that is not a success raises `honu.APIError`, or the subclass for its status code:

| Exception | Status | When |
| --------- | ------ | ---- |
| `honu.NotAuthenticated` | 401 | The username or password is wrong, or the request has no valid token. |
| `honu.PermissionDenied` | 403 | The credentials do not permit the request. |
| `honu.NotFound` | 404 | The resource does not exist. |
| `honu.Deleted` | 410 | The resource existed and has been deleted. It is a subclass of `honu.NotFound`. |
| `honu.AlreadyExists` | 409 | The resource, or a unique value of an index, already exists. |
| `honu.VersionMismatch` | 412 | The latest version is not the expected version of an update. |
| `honu.ServiceUnavailable` | 503 | The replica cannot handle the request now, such as when it is in maintenance mode. |
| `honu.APIError` | Any other | Such as 400 for an invalid request, 415 for a document type that an index cannot read, or 422 for a value that does not suit an index. |

An `APIError` has these attributes, and prints as `[status] message`:

| Attribute | Holds |
| --------- | ----- |
| `status_code` | The HTTP status code of the reply. |
| `message` | The replica's error message, or the standard text for the status code. |
| `details` | A tuple of `honu.ErrorDetail`, each with a `field` and an `error`, such as one for each field that failed validation. It is often empty. |

A `honu.Deleted` error from retrieving an object also has a `tombstone`, the metadata of the version that deleted it, or `None` if the reply does not describe one.

`honu.NotModified` is not an `APIError`. It means that a [conditional retrieve](/user-guide/python/objects/#conditional-retrieves) found no change, so keep the copy that you have.

## Connection errors

| Exception | When |
| --------- | ---- |
| `honu.RequestFailed` | A request could not be sent or its reply read, such as when the replica cannot be reached. Its `error` attribute is the [httpx](https://www.python-httpx.org/exceptions/) exception. |
| `honu.RequestTimeout` | A step of a request took longer than the [timeout](/user-guide/python/#timeouts). It is a subclass of `honu.RequestFailed` and of `TimeoutError`. |
| `honu.NotReady` | The replica was not ready before `wait_for_ready` gave up. Its `__cause__` is the last error. It is a `TimeoutError`. |

## Errors from how the client is used

| Exception | When |
| --------- | ---- |
| `honu.NoDatabase` | The DSN names no database, and the request needs one. |
| `honu.ClientClosed` | The client was used after it was closed. |
| `honu.InvalidRequest` | A request cannot be built from the arguments, such as an object ID that is not a ULID. |
| `honu.InvalidETag` | An `if_none_match` tag is not a version or `*`. It is a subclass of `honu.InvalidRequest`. |

`NoDatabase` and `ClientClosed` are also `RuntimeError`s. `InvalidRequest` is a `ValueError`.

## Configuration errors

These are raised when the client is created. All of them are subclasses of `honu.ConfigurationError`:

| Exception | When |
| --------- | ---- |
| `honu.InvalidDSN` | The DSN cannot be parsed, or names an invalid database. |
| `honu.UnknownDriver` | The DSN names a driver, as in `honu+driver://`, that the client does not support. It is a subclass of `honu.InvalidDSN`. |
| `honu.IncompleteCredentials` | A username was given without a password, or a password without a username. |
| `honu.InvalidTLSMode` | The `tlsmode` is not one of the [TLS modes](/user-guide/connecting/#tls-modes). |
| `honu.InvalidTimeout` | The timeout is not a duration, or is negative. |
| `honu.InvalidFormat` | The [format](/user-guide/python/formats/) is not lani, msgpack, or JSON. |
| `honu.TLSDisabled` | TLS settings were given with `tlsmode=disable`. |
| `honu.MutualTLSCertificate` | `tlsmode=mutual` was given without a client certificate. |
| `honu.CertificateKeyPair` | A client certificate was given without its key, or a key without its certificate. |
| `honu.CertificateConflict` | A certificate chain and a separate certificate and key were given in the same place. |
| `honu.NoCACertificates` | The CA bundle has no certificates in PEM format. |
| `honu.InvalidCertificate` | A certificate file is missing, cannot be read, or is not in the expected format. The message names the file. |
| `honu.TLSOptionsConflict` | `ssl_context` or `transport` was combined with TLS settings that cannot be used with it. |

## Name errors

`honu.InvalidName` is the error for a database, collection, or index name that breaks the [naming rules](/user-guide/python/databases/#names). It has a subclass for each rule:

| Exception | When |
| --------- | ---- |
| `honu.EmptyName` | The name is empty. |
| `honu.NameCharacter` | The name has a character other than a letter, digit, underscore, or dash. |
| `honu.NameDigitStart` | The name starts with a digit or a dash. |

You see these from `honu.names.validate_name`, which you can call to check a name. A client does not raise them itself: an invalid database in a DSN raises `honu.InvalidDSN`, and the replica refuses other invalid names with an `APIError` (400).

## Reply errors

| Exception | When |
| --------- | ---- |
| `honu.InvalidReply` | A successful reply could not be decoded, such as one with a missing field. |
| `honu.UnexpectedContentType` | A successful reply is in a format that the client cannot decode. It is a subclass of `honu.InvalidReply`. |

Both are `ValueError`s.

## Document errors

These come from the [msgpack helpers](/user-guide/python/formats/#msgpack-documents), and are `ValueError`s:

| Exception | When |
| --------- | ---- |
| `honu.UnencodableDocument` | A value cannot be encoded as a msgpack document. |
| `honu.NotMsgpack` | The MIME type of an object is not `application/msgpack`. |
| `honu.InvalidMsgpack` | The msgpack document cannot be decoded. |
| `honu.MsgpackTrailingData` | The document has data after its value. It is a subclass of `honu.InvalidMsgpack`. |

## Lani errors

These are raised when data cannot be encoded or decoded in [lani](/user-guide/python/formats/#lani). All of them are subclasses of `honu.LaniError`, which is a `ValueError`. A list or query that is cut off raises `LaniTruncated`.

| Exception | When |
| --------- | ---- |
| `honu.LaniTruncated` | The data ends before the value does. |
| `honu.LaniTrailingData` | Data is left over after a value. |
| `honu.LaniInvalidVarint` | A number's variable-length encoding is too long or too large. |
| `honu.LaniInvalidBoolean` | A boolean is not the byte `00` or `01`. |
| `honu.LaniInvalidString` | A string is not valid UTF-8. |
| `honu.LaniInvalidULID` | A value is not a ULID. |
| `honu.LaniInvalidIPAddress` | An IP address is not 4 or 16 bytes. |
| `honu.LaniOutOfRange` | A value is out of the range of its lani type. |
| `honu.LaniUnknownCode` | A code, such as a region's, has no known value, or a value has no code. |
| `honu.LaniUnrepresentableTime` | A time has no time zone, is outside the years 1677 to 2262, is exactly the Unix epoch, or is a string that is not RFC 3339. |
