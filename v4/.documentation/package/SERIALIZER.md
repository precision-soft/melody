# SERIALIZER

The [`serializer`](../../serializer) package provides Melody’s serialization infrastructure: serializer implementations, MIME constants, `Accept` header negotiation, and runtime integration helpers.

## Scope

This package is responsible for transforming values to and from `[]byte` representations based on MIME types.

## Subpackages

- [`serializer/contract`](../../serializer/contract) Public serializer contracts.

## Responsibilities

- Serializer implementations:
    - [`JsonSerializer`](../../serializer/serializer.go)
    - [`PlainTextSerializer`](../../serializer/plain_text_serializer.go), which writes a structured value as lines
- MIME constants:
    - [`MimeApplicationJson`](../../serializer/mime.go)
    - [`MimeTextPlain`](../../serializer/mime.go)
- `Accept` header negotiation:
    - [`SerializerManager`](../../serializer/serializer_manager.go)
    - [`NewSerializerManager`](../../serializer/serializer_manager.go)
- Runtime integration helpers:
    - [`ServiceSerializer`](../../serializer/service_resolver.go)
    - [`ServiceSerializerManager`](../../serializer/service_resolver.go)

## Usage

The example below demonstrates selecting a serializer from an `Accept` header and serializing a value.

```go
package main

import (
    "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func serializeByAcceptHeader(acceptHeader string, value any) ([]byte, error) {
    manager, createErr := serializer.NewSerializerManager(
        map[string]serializercontract.Serializer{
            serializer.MimeApplicationJson: serializer.NewJsonSerializer(),
            serializer.MimeTextPlain:       serializer.NewPlainTextSerializer(serializer.PlainTextSerializerConfig{}),
        },
        serializer.SerializerManagerConfig{},
    )
    if nil != createErr {
        return nil, createErr
    }

    serializerInstance, resolveErr := manager.ResolveByAcceptHeader(acceptHeader)
    if nil != resolveErr {
        return nil, resolveErr
    }

    return serializerInstance.Serialize(value)
}
```

## The plain-text serializer

[`PlainTextSerializer`](../../serializer/plain_text_serializer.go) writes a `string` and a `[]byte` as they are (a named byte slice without a text form of its own, or a pointer to a byte slice, is written as its numbers on one line, `[104 105]`), and a scalar, an `error`, an `encoding.TextMarshaler` or a `fmt.Stringer` as its text, whole, with no newline. A map, a struct or a list is written as lines, each ending with a newline, the form the framework's error body takes for a `text/plain` client:

- a map is one `key: value` line per entry in key order, the key as the map holds it, a pointer key by its address;
- a struct is written by the fields `encoding/json` writes, under their JSON names and in their order: an unexported field and a `json:"-"` field are left out, `omitempty` and `omitzero` are honoured and the fields of an untagged embedded struct are promoted;
- a value is read in this order: an `error` by its message, a `json.Marshaler` by the JSON it writes, decoded and written as lines, so a field its `MarshalJSON` leaves out is not written and a `time.Time` reads in RFC 3339, an `encoding.TextMarshaler` by its text, a `fmt.Stringer` by its text; a method declared on the pointer receiver is read wherever `encoding/json` reads it, on a pointer, on a field of a struct reached through a pointer and on an element of a list, and not on a value held by a map or handed over by value, which `encoding/json` walks by its fields as well;
- a nested map or struct is indented beneath its key, a list is one `- item` line per member, and a map or a list inside a list is indented beneath its `-`;
- a pointer is written as the value it holds and is no level of its own; nil is written as nothing, a bare label or a bare `-`; a byte slice inside a value is written as its numbers;
- a control character in a key or a value written on a line is spelled as its escape, so a value cannot end its line and write an entry of its own.

The walk is bounded by [`PlainTextSerializerConfig`](../../serializer/plain_text_serializer.go), each field a `bound.Count` that takes its default when left out:

| Field        | Default | Rule       | Unlimited                              |
|--------------|---------|------------|----------------------------------------|
| `MaxDepth`   | 8       | 1 to 1,024 | refused, since a value may hold itself |
| `MaxLines`   | 1,024   | at least 1 | admitted                               |
| `MaxBytes`   | 262,144 | at least 1 | admitted                               |
| `MaxMembers` | 16,384  | at least 1 | admitted                               |

A literal `&serializer.PlainTextSerializer{}`, built without the constructor, writes under these same defaults.

A value deeper than `MaxDepth` maps, structs and lists is written as `...`, while a scalar or a value with its own text at that depth is written, under a map key as under a list item, as is a chain of more pointers than `MaxDepth`, and a body that reaches another bound ends with `...(truncated)`. `MaxBytes` counts the keys and the values, not the indentation. A bound outside its rule panics at construction, naming the field. A method that panics, and a `MarshalJSON` or `MarshalText` that fails, is answered as an error from `Serialize`, not a panic.

## Footguns & caveats

- `ResolveByAcceptHeader("")` falls back to the serializer registered for [`MimeApplicationJson`](../../serializer/mime.go); a manager deliberately configured without one serves its first configured serializer in lexical MIME order, so an empty accept header — the client that takes anything — is always answered while any serializer is configured. Only the empty manager errors. See [`ResolveByAcceptHeader`](../../serializer/serializer_manager.go).
- Every available media type takes the quality of the **most specific** range that covers it, so an exact range wins over a wildcard whatever the header order. `*/*` therefore selects the default JSON serializer whenever one is registered. See [`acceptQualityFor`](../../serializer/mime.go).
- An `Accept` header of more than [`SerializerManagerConfig.MaxAcceptMembers`](../../serializer/serializer_manager.go) members, sixty-four when left out, at least 1 and never unlimited, since the header is the client's and every member is weighed against every serializer, (or a member of more parameters than that bound) is refused whole with [`ErrNotAcceptable`](../../serializer/serializer_manager.go): the split is bounded so a megabyte of separators cannot become a member per byte, and the members past the cap can carry a refusal the members before it do not, so the negotiation does not score the part it read. The same header makes `PrefersHtml` answer false; the compression middleware reads `Accept-Encoding` under the same sixty-four-member cap and serves identity for one past it. A legitimate header never reaches the cap.
- A range carrying `q=0` **refuses** the types it covers rather than being ignored: a refused type is never served by the negotiation. Only a header that refuses **every** type the manager can produce yields an error wrapping [`ErrNotAcceptable`](../../serializer/serializer_manager.go), which a handler wrapped by [`WrapResultHandler`](../../http/result_handler.go) answers `406 Not Acceptable` — on the **success** path. The error path does not: [`renderErrorResponse`](../../http/error_renderer.go) treats `ErrNotAcceptable` as a reason to fall back to a JSON body, so a client that refused every type still receives JSON when the request fails. A `406` is what a refusing client gets for a successful result, and a JSON error document is what it gets for a failing one. A refusal that leaves another registered type merely unmatched is a preference, not a refusal of the whole manager: `Accept: application/json;q=0` against a manager holding JSON and plain text is answered `text/plain`, the
  representation the client never rejected. A header that simply matches nothing available still receives the default representation.
- A `q` outside the RFC 7231 qvalue grammar — anything other than a zero with up to three decimal digits or a one with up to three zero decimals, where further digits are tolerated only as zeros — drops its whole member: it is neither an acceptance nor a refusal. A header whose every member is malformed matches no candidate and is answered by the manager with the default representation, exactly as a header that names nothing the manager serves; no error is returned for it — only a header that refuses every available type errors, with [`ErrNotAcceptable`](../../serializer/serializer_manager.go). See [`internal.ParseQualityValue`](../../internal/quality_value.go).
- The header is split with quoted-string awareness, so a comma or semicolon inside a quoted parameter value (for example `text/plain;version="1,2";q=0`) stays inside its member and the `q` it carries keeps covering the type it names. See [`internal.SplitOutsideQuotes`](../../internal/split_outside_quotes.go).
- Wildcard subtypes (for example `text/*`) are supported when resolving against the configured serializers. See [`matchWildcardSubtype`](../../serializer/mime.go).
- MIME values are normalized by stripping parameters (for example `; charset=utf-8`) and lowercasing. Two keys that collapse into one normalized key are refused at construction — the silent overwrite used to pick its winner by map iteration order. A typed-nil serializer instance is refused exactly like the untyped nil. See [`normalizeMime`](../../serializer/mime.go) and [`NewSerializerManager`](../../serializer/serializer_manager.go).
- Implementations of the [`Serializer`](../../serializer/contract/serializer.go) contract are wired as process-wide singletons and called from every request goroutine at once: they must be safe for concurrent use, `Serialize` must return bytes the caller owns, and `Deserialize` must leave the target owning its bytes.
- The [`Serializer`](../../serializer/contract/serializer.go) contract's `Serialize` and `Deserialize(payload, target)` are the signature of the cache's [`cachecontract.Serializer`](../../cache/contract/serializer.go), so `serializer.NewJsonSerializer()`, or a serializer of the application's own, serves as the cache serializer with no adapter. See [`CACHE.md`](CACHE.md).
- `JsonSerializer.Deserialize` into an **untyped** target (`*any`, `*map[string]any`) applies `encoding/json`'s defaults: every number decodes as `float64` — an integer beyond 2^53 comes back a **different integer** with no error (`9007199254740993` reads back `9007199254740992`) — an array comes back `[]any` whatever it was marshaled from, and an object `map[string]any`. A typed struct target decodes exactly. This is the same hazard [`CACHE.md`](CACHE.md) records for the cache round-trip and [`SESSION.md`](SESSION.md) for the session file storage; decode ids and amounts into typed fields, or carry them as strings.
- The framework consumers read the `Accept` header with every repeated line joined in order ([`joinedAcceptHeader`](../../http/error_renderer.go), through the standard library's `Header.Values`); reading it with `Header.Get` silently drops every line after the first of a list-typed field.

## Userland API

### Contracts (`serializer/contract`)

- [`type Serializer`](../../serializer/contract/serializer.go)
- [`type FormatVersion`](../../serializer/contract/format_version.go), [`FormatVersion3`, `FormatVersion4`, `FormatVersionCurrent`](../../serializer/contract/format_version.go) — the format versions of the payloads the framework writes and reads back, a session snapshot, a token store entry, a signed internal request or a backplane event; [`ApplicationConfig.SupportedFormatVersions`](../../application/application_new.go) lists those read back
- [`FormatMarkerKey`](../../serializer/contract/format_version.go) — `_melody`, the top-level key a marked payload carries its version under
- [`ErrFormatVersionRefused`](../../serializer/contract/format_version.go) — a payload whose version is not supported, a marker that is not an integer or is written twice, or an unmarked payload of a kind with no third-major form or with `FormatVersion3` not listed
- [`LegacyFormatReadWarningMessage`](../../serializer/contract/format_version.go) — the warning written once a third-major payload was read and translated, at most once a minute per payload kind for the whole process
- [`LegacyFormatRefusedWarningMessage`](../../serializer/contract/format_version.go) — the warning written when a payload is refused by its format version, at most once a minute per payload kind for the whole process; the read still answers `ErrFormatVersionRefused` each time

### Serializers (`serializer`)

- [`NewJsonSerializer`](../../serializer/serializer.go)
- [`NewPrettyJsonSerializer`](../../serializer/serializer.go)
- [`NewPlainTextSerializer(config PlainTextSerializerConfig)`](../../serializer/plain_text_serializer.go)
- [`type PlainTextSerializerConfig`](../../serializer/plain_text_serializer.go) — the four bounds of the lines a structured value is written as

### Exact JSON (`serializer`)

- [`DecodeExactJson(payload []byte, target any) error`](../../serializer/json_exact.go) — decodes as `json.Unmarshal` does, except that a key decoded into a struct field must equal its JSON name exactly, a key in another case left out like an unknown one; one pass over the payload, an interface holding a pointer followed as `json.Unmarshal` follows it, and a value that decodes itself handed its original bytes. Built with Go 1.27, a field under the `embed` option of a json tag is read as `encoding/json` resolves it: the fields of an embedded struct are keys of the parent, each matched exactly, and an embedded map with string keys or raw value (`json.RawMessage`, `jsontext.Value`) takes every key no field is named after, a field's name in another case included; that last key is left out where the field carries `case:ignore`. Go 1.26 does not know the option and reads such a field under its Go name
- [`EncodeMarkedJson(value any) ([]byte, error)`](../../serializer/json_exact.go) — encodes a value that encodes as an object with `"_melody": 4` before its own keys, refusing one that is not an object or already carries the key
- [`ResolveSupportedFormatVersions(declared []serializercontract.FormatVersion, field string)`](../../serializer/json_exact.go) — resolves a declared list as the application resolves its own, nil the current version and `FormatVersion3`, an empty list the current version alone, a version without a translator or listed twice refused naming the field

### Manager (`serializer`)

- [`NewSerializerManager(serializersByMime map[string]serializercontract.Serializer, config SerializerManagerConfig)`](../../serializer/serializer_manager.go) — a configuration field outside its rule is answered as the error, naming the field
- [`type SerializerManagerConfig`](../../serializer/serializer_manager.go) — `MaxAcceptMembers`, the zero value the default
- [`type SerializerManager`](../../serializer/serializer_manager.go)
    - [`Get(mime string) (serializercontract.Serializer, bool)`](../../serializer/serializer_manager.go) — the serializer registered for one media type, with the flag that tells an unregistered type from a nil one
    - [`ResolveByAcceptHeader(acceptHeader string)`](../../serializer/serializer_manager.go)
- [`ErrNotAcceptable`](../../serializer/serializer_manager.go) — reports that the accept header refused every media type the manager can produce, so no representation can be served

### Runtime integration (`serializer`)

- Service names:
    - [`ServiceSerializer`](../../serializer/service_resolver.go)
    - [`ServiceSerializerManager`](../../serializer/service_resolver.go)
- Runtime resolvers:
    - [`SerializerMustFromRuntime`](../../serializer/service_resolver.go)
    - [`SerializerFromRuntime`](../../serializer/service_resolver.go), `(Serializer, error)`, a typed nil answered as an error
    - [`SerializerManagerMustFromRuntime`](../../serializer/service_resolver.go)
    - [`SerializerManagerFromRuntime`](../../serializer/service_resolver.go), `(*SerializerManager, error)`

Which id answers what. `ServiceSerializer` is the **default serializer** — the JSON one, registered by the application boot behind a `Has` gate, so an application or module registering the id first substitutes it; it is what the two `Serializer*FromRuntime` resolvers answer, and nothing else reads it. `ServiceSerializerManager` is what **content negotiation** reads: a response's media type is chosen by the manager from the request's `Accept` header, so registering a serializer of your own under the first id changes what those two resolvers hand a caller, and what a request is served only on the fallback path [`WrapResultHandler`](../../http/result_handler.go)'s normalization takes when the manager is absent or the negotiation itself failed. To add a media type — xml, msgpack, cbor, `application/vnd.api+json` — register the manager id with a manager built by `NewSerializerManager` carrying the wider map; the boot gates that id too, so the registration is a substitution rather than a
duplicate-registration exit.
