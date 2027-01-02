---
title: Error Replies
weight: 40
---

When a request fails, Honu sends an HTTP error status with a [Reply](/architecture/lani/#reply) body in the content type the client accepts: JSON, msgpack, or lani. A client that accepts none of these receives the message as plain text. The status code says what kind of failure it was, and the reply's `error` field says why:

```json
{
  "success": false,
  "error": "collection with specified ID or name does not exist"
}
```

An error the server did not expect, such as a failed disk read, is sent as `500 Internal Server Error` with a generic message. The details are written to the server log instead, so that internal state is never sent to a client.

## Invalid requests

A request with invalid fields receives `400 Bad Request` with every invalid field listed in `errors`, so a client can correct them all at once rather than one per request. Each entry gives the field and what is wrong with it. For example, creating a collection with no name and an index that has an unsupported type and no field receives this reply:

```json
{
  "success": false,
  "error": "3 validation errors occurred",
  "errors": [
    {"field": "name", "error": "identifier names cannot be empty"},
    {"field": "indexes[0].type", "error": "only UNIQUE and INDEX indexes can be created"},
    {"field": "indexes[0].field", "error": "an index requires a field with a dot path name and a type that can be indexed"}
  ]
}
```

The field is named the way the client sent it:

- A field of the request body uses its JSON name. A nested field is joined to its parent with a dot, and an element of a list adds its index in brackets, as in `indexes[0].type`.
- A query parameter uses the parameter name, such as `start` or `data`.
- A rule that involves several fields names all of them, such as `value or prefix` for an index query that sets both.

When only one field is invalid, `error` is that field's full message, such as `missing version: this field is required`, and `errors` still lists the field.

These requests are validated this way:

| Request | Fields |
| ------- | ------ |
| Create a collection | `name`, and the `name`, `type`, and `field` of each index; index names must be unique |
| Create an index | `name`, `type`, and `field`; the name must not be used by another index of the collection |
| Update an index | `id`, `name`, `type`, `field`, and `ref`, none of which can be changed |
| Create or update a peer | `pid`, and each address, such as `addresses[1]` |
| Create a user | `username` and `password` |
| Change a password | `password` |
| Restore an object version | `version`, which must be in the PID.VID format |
| List objects | the `start`, `tombstones`, and `destroyed` parameters |
| Query an index | the `value`, `prefix`, `start`, and `end` parameters, at most one kind of match, and the `data` parameter |

A value that cannot be used with a specific index, such as text in an INT index, is not a field error: the reply names the index instead (see [Queries](/architecture/storage/indexes/#queries)).

## Errors in Go

The server and the Go client share the error types in the `errors` package. On the server, a handler returns an error and the server renders it:

- A `*errors.StatusError` is sent with its `Code`, and its `Message` becomes the reply's `error`.
- `errors.ValidationErrors` is sent as a 400 that lists its fields. Build it with `errors.ValidationError` from field errors such as `errors.MissingField` and `errors.InvalidField`, usually in a request type's `Validate` method.
- Any other error is logged and sent as a 500.

The server finds a status error with `errors.As`, so an error can be wrapped with `%w` and keep its status. `errors.StatusCode(err)` returns the code the server would send.

The Go client returns every reply whose status is not 2xx as a `*errors.StatusError`, with the reply's `errors` in its `Fields`.
