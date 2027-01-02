# OPENAPI

The [`openapi`](../../openapi) package generates an OpenAPI 3.0 document from Melody's registered routes and DTO types, with no external dependencies. It powers a CLI command that emits a spec for generating typed clients.

## Scope

OpenAPI generation is opt-in. The generator reads route metadata from the [`http`](HTTP.md) router (paths, methods, path parameters) and merges it with a userland-provided [`Registry`](../../openapi/registry.go) that describes request/response DTOs and summaries per route name. Schemas are derived by reflection over Go structs, reusing the same `json` and `validate` struct tags the rest of the framework uses.

## Responsibilities

- Describe operations per route:
    - [`Registry`](../../openapi/registry.go)
    - [`NewRegistry`](../../openapi/registry.go)
    - [`Descriptor`](../../openapi/registry.go)
    - [`TypeOf`](../../openapi/registry.go)
    - [`Response[T]`, `ResponseDescription`](../../openapi/registry.go)
- Generate the document:
    - [`Generate`](../../openapi/generator.go)
    - [`VerifyDescriptors`](../../openapi/generator.go) — the refusal `Generate` would answer, without building the document; the application's boot runs it
    - [`Document`](../../openapi/document.go) and the OpenAPI 3.0 object model (`Document`/`Schema` carry `servers`/`security`/`tags`/`externalDocs` and `description`/`maximum`/`exclusiveMaximum`)
- Build schemas from Go types:
    - [`schemaFromType`](../../openapi/schema.go) (internal; reads `json` and `validate` tags)
- Emit the document from the CLI:
    - [`GenerateCommand`](../../openapi/generate_command.go)
    - [`NewGenerateCommand`](../../openapi/generate_command.go)
- Serve the document from a live route (e.g. `GET /openapi.json`):
    - [`SpecificationHandler`](../../openapi/spec_handler.go) (reuses `Generate` against the running router and the registry and info of the first request's scope, once, so every load-balanced instance serves the same spec)
- Resolve the registry as a container service:
    - [`ServiceOpenApiRegistry`, `RegistryMustFromResolver`](../../openapi/service_resolver.go)

## How generation works

[`Generate`](../../openapi/generator.go) walks the router's `RouteDefinition` list. For each route it:

- converts the Melody pattern to an OpenAPI path — `:id` segments become `{id}` path parameters (the `{id}` spelling is refused by the router at registration, so none reaches the generator); a catch-all (`*rest...`, or a trailing `*rest`) becomes `{rest}` and **ends the documented path**, because the router refuses a catch-all written before the last segment — a mid-pattern `*name` without the dots is a single-segment wildcard and keeps its tail; the router serves the catch-all's parent with an empty rest, so `/files/*path` is also described at `/files`, operation id `<name>.without.path`, as an optional tail is, unless the catch-all's requirement refuses an empty value;
- maps each HTTP method to an `Operation` keyed by the route name as `operationId` — `<name>.<method>` when the route is documented on more than one method; a route registered without a name carries no operationId, the field being optional and two unnamed routes otherwise sharing one. A route registered with **no** method list answers every verb, so it is documented on all eight path item verbs, each with its own operationId; a verb the format cannot model (the router registers any string) is named in the path item's `description` instead of being dropped without a trace; two published operations under one operationId — a route named like another route's `<name>.<method>`, or like an optional tail's `<name>.without.<parameter>` — are refused by `Generate` and `VerifyDescriptors`, naming the operationId and both routes;
- enriches the operation from the [`Registry`](../../openapi/registry.go) when a [`Descriptor`](../../openapi/registry.go) is registered for the route name (summary, tags, request body, responses); a described `RequestBody` on a route none of whose methods takes a body (`GET`, `HEAD`, `DELETE`, `OPTIONS`, `TRACE` only) is refused naming the route, and each operation, as each `Registry.Get`, holds its own copy of the described body, its schemas included. The request body has one source: the descriptor's `RequestType`, else the type the route declared through `RouteOptions.RequestType`, which `HandleJson` sets, a descriptor naming another type than the route refused naming the route, an error from `Generate` and `VerifyDescriptors` that the boot panics with; a body no Go type derives, a multipart upload's, is the descriptor's `RequestBody`, published as written, and a descriptor carrying it beside a request type, its own or the route's, is refused the same way; a descriptor filed under
  an empty name or a name no route carries is refused the same way, and an unnamed route reads no descriptor. The application runs the same checks through [`VerifyDescriptors`](../../openapi/generator.go) at boot, in every mode, so a refused descriptor stops the boot instead of failing the first read of the document. The responses are visited in status order, so component naming — and with it the whole document — is byte-stable across runs;
- never overwrites an operation another route already wrote unless the router would serve it instead: where two patterns converge on one converted path, the route the router would serve wins, the higher `Priority()` first and then the earlier registration, exactly as in the router's match order, decided for every slot before any operation is built, so a displaced route leaves no schema in `components`. Two routes whose paths differ only in a parameter's name (`/items/:id` beside `/items/:slug`, which the router serves apart by their requirements) are refused by `Generate` and, at boot, by `VerifyDescriptors`, naming both routes and both paths: OpenAPI forbids two templated paths of one hierarchy, and a strict validator refuses the document; name the parameters alike.

### A trailing run of optional parameters becomes one path item per prefix

The router ends a route wherever only optional segments remain, so one path key would describe only part of what answers. OpenAPI 3.0 forbids `required: false` on `in: path`, which leaves no way to say "optional" inside a single path item — so [`expandOptionalTailSegment`](../../openapi/generator.go) emits every shape as a separate path item, one per prefix from which only optional segments remain, then the whole pattern:

| Melody pattern | Emitted paths                   |
|----------------|---------------------------------|
| `/users/:id?`  | `/users` and `/users/{id}`      |
| `/a/:x?/:y?`   | `/a`, `/a/{x}` and `/a/{x}/{y}` |

Only the `:name?` spelling is expanded: the router refuses a brace segment such as `{id?}` at registration, so none reaches the generator. An optional segment followed by a required one is not expanded, and a pattern that shortens to nothing becomes `/`.

The two operations share the descriptor's summary, description, tags, request body and responses. They differ in two ways:

- the shortened form declares **no path parameter**, since the segment it would describe is not there;
- it gets a distinct operation id, `<id>.without.<parameters>` — `users.show.without.id` beside `users.show`, `a.show.without.x.y` and `a.show.without.y` beside `a.show` — because operation ids must be unique across the document; the mirror of an unnamed route carries none.

A mirror competes for the shortened path as the route it mirrors, by the router's own rule: the route the router would serve on that path owns the operation, the higher `Priority()` first and then the earlier registration. A route registered at the shortened path therefore wins over the mirror when it has the higher priority, or the same priority and the earlier registration; the mirror wins otherwise, since the router then serves the optional route on that path.

Schemas come from reflection over the DTO types in the descriptor. Struct fields use their `json` tag for the property name (skipping `-` and unexported fields), and `validate` tags shape the schema. The mapping mirrors what the runtime validator actually enforces, and the rule that governs every branch is **fail-closed**: the document may refuse more than the server (each over-approximation is declared in [`schema.go`](../../openapi/schema.go) with its reason), but it never advertises a value the validator refuses:

- `notBlank` → the property is `required` and non-nullable on every kind; on a genuine string it adds a `minLength: 1` floor, and on **any other shape** — `[]byte` and `time.Time` included, both rendered as strings — the rule refuses the value itself (`ruleTypeMismatch`), so the field is advertised unsatisfiable;
- `notEmpty` → `required`, non-nullable, and the matching floor per shape (`minLength` / `minItems` / `minProperties`); a struct or scalar carrying it is unsatisfiable, exactly as the validator rejects those outright; a non-pointer fixed-length array of length one or more is not listed `required`, since the validator never rejects it;
- `email`, `alpha`, `numeric`, `alphanumeric` → `format: email` / an anchored character-class `pattern` on a genuine string; on any other shape the constraint refuses every non-null value while passing a nil pointer, so a nullable field is advertised as accepting exactly `null` and a non-nullable one as unsatisfiable;
- `min` / `max` → `minLength` / `maxLength` on genuine strings only, mirroring the validator's string-length checks; on every other shape the same nil-skipping refusal applies. `min`/`max` are deliberately never emitted as numeric `minimum`/`maximum` or array `minItems`/`maxItems`, because the validator enforces no such bound;
- `greaterThan` / `lessThan` → exclusive `minimum` / `maximum` on numeric fields (a negative bound is a legitimate declaration), a bound past 2^53 that a json number does not carry exactly being published as a nearby number past it, not exclusive, so the document may refuse a few integers the validator accepts; on a non-numeric field the constraint rejects every value, so the field is unsatisfiable; a numeric kind that writes itself with `MarshalText` is published as its text and the rule named in the description, since a bound on the number says nothing of the text;
- `regex` → `pattern`, emitted verbatim on a genuine string when it compiles and reads alike in RE2 and ECMA-262 (a flag or named group, a POSIX class, `\A`, `\z`, `\p`, `\x{...}`, `\s` or `\S`, whose ECMA-262 set adds `\v` and the Unicode spaces, a class opening with `]` (`[]a]`, `[^]a]`), which ECMA-262 reads as an empty class or any character, or another letter escape leaves the pattern out and names `regex` in the description); an uncompilable pattern advertises `maxLength: 0` (the validator accepts only the empty string there); the validator accepts the empty string whatever the pattern says, so an optional field whose pattern refuses it is published stricter than it is read: write `^$|` before the pattern where a client sends one; on a non-string shape the non-string refusal wins;
- a rule the validator refuses **at construction** — a bare parameterized constraint (`min`, `max`, `greaterThan`, `lessThan`, `regex` with no value), an empty `regex` pattern, a malformed or negative `min`/`max` bound, a malformed tag, a tag that parses to no rule at all — fails the whole field closed before any value is examined: the field is advertised unsatisfiable **and listed `required`**, because the absent zero value goes through the same refused rule and a payload omitting the field is rejected too.

Slices map to arrays (a `[]byte` to `string` / `format: byte`); maps to objects with `additionalProperties`; a `json.Number` maps to `number`, or to `string` under the `,string` option, its text rules left to the validator, since a length or a pattern says nothing of a number on the wire. A nil slice or map is written as `null`, which the document does not say: a handler answers an empty one (`[]Row{}`), so a strict client reads a list with no rows. A named struct type is emitted once into `components/schemas` and referenced by `$ref`, so a type reused across operations is defined a single time. A nullable pointer to a named struct is wrapped as `{"allOf":[{"$ref":…}],"nullable":true}` (OpenAPI 3.0 ignores `$ref` siblings, so the nullability would otherwise be lost). Self-referential types terminate through the `$ref`. A tag on a `$ref` field is read against the shape the component stands for — a struct or a named collection — with the same refusals as inline; an unsatisfiable
reference is contradicted with a type-agnostic `not: {}` beside the `$ref`.

### The validator lockstep

[`schema.go`](../../openapi/schema.go) is a hand-written mirror of the [`validation`](VALIDATION.md) package's semantics: the production code deliberately does **not** import `validation`, so the generator keeps a dependency-free surface. What holds the two in step is not the prose — it is [`schema_test.go`](../../openapi/schema_test.go), the only file in the tree where `openapi` reaches `validation` (a test-only import). Its oracle is semantic, over values: every tag class crossed with every field shape is built into a real struct type, the document's verdict on a value is read from the generated facets alone, the validator's verdict comes from `validation.NewValidator(validation.ValidatorConfig{}).Validate` on the same value, and the document is never allowed to advertise a value — or an absence — the validator refuses. The declared divergences are enumerated in the test with their reasons. Today there are two: `minLength` cannot express `notBlank`'s whitespace-only rejection; and a
rule name the mirror does not know, a typo or a constraint the application registered through `RegisterConstraint`, which the stock validator refuses for every value and which the document names in the field's `description` instead of modelling, on a `$ref` field too, whose reference is then wrapped in `allOf` since OpenAPI 3.0 ignores a sibling of `$ref`.

When the validator's semantics change, this mirror must change in the same session — and the lockstep suite is what turns a forgotten half into a red test instead of a silently wrong published contract. Do not replace it with assertions on the mirror's own predicates: an oracle written on predicates pins the branches of the current repair and goes blind at the next divergence.

### Types that marshal themselves

`encoding/json` promotes an embedded type's `MarshalJSON` to the enclosing type and then emits that embed's encoding for the whole value, never visiting the sibling fields — so advertising the promoted properties of such a struct would describe a body that is never sent.

The generator follows that rule as far as reflection can take it: it advertises the promoted encoding where the wire form is derivable from the type, and keeps the object schema everywhere else. In practice the derivable case is an embedded `time.Time` — `time.Time` mapping to `string` / `date-time` is an instance of the general rule rather than a special case — because for any other codec the bytes are whatever its `MarshalJSON` writes, which reflection cannot read.

Which embed's codec is promoted is resolved the way Go builds a method set, not by reachability ([`promotedMarshalerOrigin`](../../openapi/schema.go)): the codec at the **shallowest embedding depth** wins, embeds tied at that depth promote nothing, and a **non-struct** embed competes like any other. A depth-1 marshaler embed that writes an object therefore keeps its object schema even when a `time.Time` sits below it, and the `date-time` string is emitted **only** when `time.Time` is the type the promotion actually travelled from ([`promotesEmbeddedTimeCodec`](../../openapi/schema.go)).

The surrounding fields are described as an object in each of these cases:

- an enclosing type that does not itself implement `json.Marshaler` promotes nothing, so its own fields are described. Two embedded codecs tied at the shallowest depth are an instance of this rather than a separate rule — Go promotes neither, so the enclosing type is not a `json.Marshaler` at all. (Where one of the tied embeds is a `time.Time`, its `MarshalText` is then promoted unopposed and `encoding/json` falls back to it, so the wire is a date-time string while the schema stays an object; recognising that would mean modelling the whole codec precedence, not just the promoted-time case.)
- a promoted codec with a **pointer receiver** reached through a pointer embed, and a codec reached through an **embed cycle**. Reflection cannot attribute either to a declaring type, so the promotion is left unresolved and the object schema stands — the safe direction, since guessing the other way would advertise a string for every such shape.
- a promoted `MarshalText` fallback, a user `json.Marshaler` embed, and an **embedded marshaler interface**. For those the bytes are whatever the codec writes, which reflection cannot read, so the fields are described rather than a wire form guessed at. A pointer-receiver codec on a **value** embed also lands here, and correctly: it stays out of the enclosing value's method set, so `encoding/json` spreads the fields for a value exactly as the schema says.

A type that **declares its own codec**, with no embed carrying one, is described by that codec rather than its Go kind: its own `MarshalText` publishes a string, so a `uuid.UUID` or a `netip.Addr` is `type: string`, and its own `MarshalJSON` publishes an unconstrained schema, since reflection cannot read what it writes, so a `json.RawMessage` or a decimal accepts any value. `MarshalJSON` wins when a type declares both, as `encoding/json` reads it, and only the value method set counts.

#### The `,string` option, per direction

`encoding/json` applies the `,string` option to a field whose type has a codec of its own in one direction only: `MarshalJSON` or `MarshalText` writes the value with the option unread, while a decoded body is always a JSON string whose content is handed to the reader. The generator describes each direction for what it is, on integer, float, boolean and string fields:

| the field's type reads through | response form                                                              | request form                                                                                                          |
|--------------------------------|----------------------------------------------------------------------------|-----------------------------------------------------------------------------------------------------------------------|
| no codec                       | the codec's when one writes the type, else the quoted scalar (`^-?[0-9]+$`) | the quoted scalar, a plain string for a string                                                                       |
| `UnmarshalJSON`                | the same                                                                   | `type: string`, any non-empty JSON string: the decoder refuses `""`, which the schema does not say                     |
| `UnmarshalText`                | the same                                                                   | `type: string` under the pattern `^".*"$`: a JSON string inside a string, `"\"x\""`, the only text its reader is handed |

A program built with Go 1.27 hands a type's own reader the value as sent, the option unread, and the generator asks the build which it is: the request form is then any value for `UnmarshalJSON` and a plain `type: string` for `UnmarshalText`, and no type refuses what it wrote. A client generated from one build's document sends the other's reader another text, so publish the document from the build that serves.

The `validate` tag is judged on the decoded value in both forms; a bound on a value its own reader decodes says nothing of the text, so the request form names the rule in its `description` instead, as it does for a string `MarshalJSON` writes and no codec reads, whose wire text holds the inner quotes. A string without a codec, or with `MarshalText` alone, stays a plain string in both forms, its rules read as facets, since its double-encoded form has no faithful schema.

A type written as `"5"` that reads through `UnmarshalText` refuses `"5"` back. The document describes it as it is, and the boot writes the [boot warning](SECURITY.md#boot-warnings) `openapi.unreadableStringOption`, once per type and field, naming the first route that describes it: declare `MarshalText` beside `UnmarshalText` and drop the option.

One shape is out of reach in the opposite direction: a `MarshalJSON` **declared on the enclosing type** while an embed also carries one. `reflect.Method` carries no declaring type, so the declaration and the promotion are indistinguishable and such a type resolves to its embed — a `time.Time` embed then keeps the `date-time` string while the wire form is whatever the declared codec writes.

The framework validator resolves the promotion with the same rules and **skips** a struct whose promoted codec is `time.Time`'s and that refuses an object body ([`promotesValidationTimeCodec`](../../validation/validator.go)) — a struct whose own `UnmarshalJSON` accepts an object is advertised as the string and still validated —, so the mirror and the validator agree on this shape: the mirror advertises the date-time string and the validator enforces none of the constraints the struct declares. They previously disagreed — the mirror advertised the string while the validator enforced, say, `notBlank` on a sibling `encoding/json` can never populate, which rejected every body the type is able to decode.

#### The `embed` option

In a program built with Go 1.27, a field under the `embed` option of a json tag is described as `encoding/json` reads and writes it, which [`EmbedOptionOf`](../../internal/exactjson/exact_json.go) asks of the build: the properties of an embedded struct are the parent's own, by the same dominance rules as a Go embed; an embedded map with string keys is the parent's `additionalProperties`; an embedded raw value adds nothing, since an object schema already admits other members. The rules of an embedded map judge the members it holds, which no facet of the whole object says, so the description names them. The validator walks such a field alike and names a fault inside it as the payload spells the member. Built with Go 1.26, which does not know the option, the field is a property under its Go name.

### Component naming

A component key is derived from the Go type name, sanitized to the key grammar ([`sanitizeComponentName`](../../openapi/schema.go)). Two distinct types that share a bare name (for example `product.Request` and `order.Request`) are disambiguated with a numeric suffix — `Request`, then `Request2`, `Request3`.

A type whose request and response forms differ (see [The `,string` option, per direction](#the-string-option-per-direction)), itself or through a type it holds by pointer, slice, map or embed, is published as two components; every other type keeps one. The response form keeps the type's name. The request form takes, in this order:

1. the descriptor's `RequestSchemaName`, which names the component of `RequestType` on every route that takes the type, whatever the order of the routes; the types inside it are not named by it;
2. the type's own name, when no response describes the type;
3. the name of the response form with the suffix `Request`, numbered like any other name when it is taken.

`Generate` and, at boot, `VerifyDescriptors` refuse a `RequestSchemaName` naming the route, the type and the name when it holds a character outside `A-Z a-z 0-9 . _ -`, when it already names another component, when it is a name one of several types sharing a bare name could get (`Order` or `Order2` for two types named `Order`, since the order of the routes numbers them, its own type's included), when two descriptors give one type two names or two types one name, and when it would have no effect: a request with no component of its own (no request type, a scalar, a slice, an anonymous struct, a hand-written `RequestBody`, a route that publishes no body) or a type whose two forms are the same.

```go
registry.Describe("orders.create", openapi.Descriptor{
    RequestType:       openapi.TypeOf[Order](),
    RequestSchemaName: "OrderInput",
    Responses:         []openapi.ResponseDescription{openapi.Response[Order](201)},
})
```

**Instantiated generics** need more than that. Go reports type arguments as part of the type name — `Page[github.com/acme/app/api.User]` — and neither the brackets nor the import paths survive as a component key: the key grammar admits only letters, digits, `.`, `-` and `_`, and a raw `/` splits the `$ref` JSON pointer into tokens that resolve to nothing. So import paths are dropped and the remaining punctuation folded to a single underscore:

| Go type name                         | Component key   | `$ref`                               |
|--------------------------------------|-----------------|--------------------------------------|
| `Page[github.com/acme/app/api.User]` | `Page_api.User` | `#/components/schemas/Page_api.User` |

Dropping the import path keeps the qualified type name that carries the meaning, and the key stays derived only from the type, so it is stable across runs. Two instantiations that differ only in the folded punctuation fold to the same key; the numeric suffix above then separates them (`Page_api.User2`).

## Usage

Describe operations in a registry; the application registers the command once the registry is a service:

```go
registry := openapi.NewRegistry()
registry.Describe("products.create", openapi.Descriptor{
    Summary:     "Create a product",
    Tags:        []string{"products"},
    RequestType: openapi.TypeOf[ProductCreateRequest](),
    Responses: []openapi.ResponseDescription{
        openapi.Response[ProductView](201),
        openapi.Response[ProductConflict](409),
    },
})
```

Register the registry as `ServiceOpenApiRegistry` and the `Info` as `ServiceOpenApiInfo`; the generate command and the spec handler both resolve them from the container.

A descriptor's `Security` lists the requirements its operation admits, any one of them, each naming schemes described through `DescribeSecurityScheme`; `Generate` publishes every described scheme under `components.securitySchemes` and copies the requirements onto each operation of the route, and a requirement naming a scheme the registry does not describe is refused by `Generate` and `VerifyDescriptors` like a descriptor of no route.

`Describe` stores a copy of the descriptor's `Tags`, `Security` and `Responses` and `Get` answers a copy, an entry of `Responses` repeating a status replacing the earlier one in its place, so a tag list built once and appended to between routes describes each route with the tags it had at that moment, and a reader of `Get` cannot write into the registry from the request path.

A response with no body is `openapi.ResponseDescription{Status: 204}`, documented with an `application/json` media type and an empty schema; a route with no response at all is documented with a single `default` response.

Run it to emit the document:

```bash
app melody:openapi:generate            # prints to stdout, the document alone (--quiet defaults to true here; --quiet=false brings the run banner back); a diagnostic (an info service missing) goes to the journal — a command's console journal is stderr — never ahead of the json; a logger the application SUBSTITUTED for the container's is not read (the contract exposes no writer), so keep such a logger off stdout, or use --out
app melody:openapi:generate --out openapi.json
```

A relative `--out` is anchored at the project directory (`kernel.project_directory`), exactly as the wiring command anchors its own, with the parent directories created on the way; the write lands through a temp file and a rename, and an existing file that does not hold a JSON document — someone's source a mistyped `--out` points at — is refused rather than replaced. The command is auto-registered by the application when the container carries `ServiceOpenApiRegistry`; [`NewGenerateCommand()`](../../openapi/generate_command.go) is its constructor, the command resolving the `Info` and the `Registry` through the run's scope at run time, and it says so when no `ServiceOpenApiInfo` is registered — on its writer when `--out` names a file, in the journal otherwise, since the tolerant [`InfoFromResolver`](../../openapi/service_resolver.go) then answers an empty `Info` and the document's required title and version are empty strings.

The example application registers a registry and its info (`config/openapi.go`) that describe its routes, and the framework registers the command.

## Footguns & caveats

- The descent into a type stops at 64 levels and describes the position there as any value, with a description naming the bound: `Generate` runs inside the spec handler, where a stack overflow is fatal and cannot be recovered, so the bound is a stack backstop rather than a figure to tune, and no type a client reads from a document nests that deep.
- Generation is opt-in and userland-wired; routes without a registered descriptor still appear (path, method, path parameters) with a single `default` response, and with a request body only when the route declared its request type.
- **The document enumerates every route the router carries** — internal, administrative and authentication routes included, with their methods and path-parameter names. There is no per-route opt-out. An application that mounts [`SpecificationHandler`](../../openapi/spec_handler.go) decides who can read that enumeration with the same firewall rules as any other route; mounting it public publishes the whole route table deliberately; the example mounts it in its internal zone, readable by `ROLE_ADMIN` alone.
- [`Registry.Describe`](../../openapi/registry.go) belongs to **boot** — module construction, before the application serves. It writes a plain map the spec handler reads on the request path with nothing synchronizing the two, so the registry is a boot registry of the same class as the router's route tree: `Application.Run` marks it serving through [`Registry.MarkServing`](../../openapi/registry.go), a door behind a token only the framework can build, a token it did not build refused, at the moment it marks the configuration — before the listener opens, so every `Describe` of the wiring phase precedes it — and a `Describe` issued from then on is refused at the door, naming the route — the way the router refuses a late route — where it used to be a concurrent map write under the spec handler's readers, which Go answers by killing the process. A registry built by hand and never marked keeps admitting descriptions.
- [`SpecificationHandler`](../../openapi/spec_handler.go) builds the document on the first request it serves and answers every later request those bytes: the router and the registry are frozen once the application serves, so the reflection walk runs once per handler. It resolves the registry and the info from the first request's scope as the generate command does: a container with no registry panics on the resolution, and one with no info service serves an empty info block.
- A `regex` pattern is validated with Go's RE2, while OpenAPI 3.0 prescribes the ECMA-262 dialect for `pattern`: a pattern carrying a construct only RE2 reads is not published, the description naming `regex` instead, so the document under-constrains rather than contradicts; keep to the common subset to have it published.
- The router normalizes trailing slashes, so generated path keys have no trailing slash even when the route pattern does.
- `validate` tag rules are comma-separated, and the schema mapping splits them exactly as the runtime validator does: a comma inside a `()` group, a `[...]` character class, a `{n,m}` quantifier or behind a backslash stays part of its pattern; a quote is a literal character, so a quoted comma splits and the half without `=` refuses the tag in both layers. Only a bare top-level comma is a rule separator — in both layers alike, since that is the tag grammar itself — so a pattern that genuinely needs one escapes it (`\,`). The parse of a tag is memoized on the tag text: the mirror asks nine questions of every tagged field, and a document is generated by every `Generate` call and every run of the generate command, the spec handler generating once. The memo is not evicted and the key space is the set of distinct tags the program declares, which for types written in source no request can grow; a program building types at run time with `reflect.StructOf` must not build their `validate` tags
  per request, since each distinct one is retained for the life of the process.
- Reused named struct types are emitted once into `components/schemas` and referenced by `$ref` (see "How generation works"); an unnamed (anonymous) cyclic struct falls back to a generic `object` to avoid infinite recursion.
- **A misconfigured tag is published as an unsatisfiable required field**, not hidden: a bare `min`, a `max=-1`, an empty `regex` pattern or a malformed bound makes the validator reject every payload, and the document says so (an impossible facet window, `not: {}` on a reference) instead of advertising a satisfiable contract the server refuses on every request. A spec-driven client failing on such a field is reporting the server's real behaviour — fix the tag.
- A `validate` tag declared **inside** a struct whose promoted JSON codec is `time.Time`'s is neither advertised nor enforced: the schema for such a value is a `date-time` string with no properties to hang a constraint on, and the validator skips the struct outright while it refuses an object body (one whose own `UnmarshalJSON` accepts an object is still validated). A tag on the **field holding** that struct still applies, since it constrains the field rather than anything inside it.

## Userland API

### Types (`openapi`)

- [`Document`, `Info`, `Components`, `PathItem`, `Operation`, `Parameter`, `RequestBody`, `ResponseObject`, `MediaType`, `Schema`](../../openapi/document.go)
- [`SecurityScheme`, `SecurityRequirement`](../../openapi/document.go), with the constants `SecuritySchemeTypeApiKey`, `SecuritySchemeTypeHttp`, `SecuritySchemeInHeader`, `SecuritySchemeInQuery` and `SecuritySchemeInCookie`
- [`Registry`](../../openapi/registry.go)
- [`Descriptor`](../../openapi/registry.go), [`ResponseDescription`](../../openapi/registry.go)
- [`GenerateCommand`](../../openapi/generate_command.go)

### Functions (`openapi`)

- [`NewRegistry() *Registry`](../../openapi/registry.go)
- [`(*Registry).Describe(routeName string, descriptor Descriptor) *Registry`](../../openapi/registry.go)
- [`(*Registry).DescribeSecurityScheme(schemeName string, scheme SecurityScheme) *Registry`](../../openapi/registry.go) — publishes a scheme under `components.securitySchemes`, refused under an empty name and once the registry serves; [`(*Registry).SecurityScheme(schemeName string) (SecurityScheme, bool)`](../../openapi/registry.go) reads it back
- [`TypeOf[T any]() reflect.Type`](../../openapi/registry.go)
- [`Response[T any](status int) ResponseDescription`](../../openapi/registry.go) — builds one entry of `Descriptor.Responses`, a status repeating another replacing it; `Describe` panics with `an openapi response status is outside 100-599`, naming the route and the status, for a status below 100 or above 599, the zero of a `ResponseDescription` written without one included
- [`Generate(options GenerateOptions) (*Document, error)`](../../openapi/generator.go) — [`GenerateOptions`](../../openapi/generator.go) carries the `Info`, the `RouteDefinitions`, the `Registry` (nil generates every route undescribed) and the document's top-level `Servers`, `Tags` and `Security`, published as given; a descriptor the routes refuse is answered as the error, the same refusal `VerifyDescriptors` answers, and no document
- [`NewGenerateCommand() *GenerateCommand`](../../openapi/generate_command.go) — resolves the `Info` and the `Registry` from the run's scope at run time; the framework registers it when the registry is registered
- [`const GenerateCommandName`](../../openapi/generate_command.go) (`melody:openapi:generate`) — the name the generate command registers under
- [`SpecificationHandler() httpcontract.Handler`](../../openapi/spec_handler.go) — resolves the `Registry` and the `Info` from the first request's scope and builds the document once, an absent info serving an empty info block
- [`RegistryMustFromResolver(...)`](../../openapi/service_resolver.go) — resolve the registry registered under `ServiceOpenApiRegistry`
- [`InfoFromResolver(ctx context.Context, resolver containercontract.Resolver) (Info, error)`](../../openapi/service_resolver.go) — the tolerant reader of `ServiceOpenApiInfo`, answering an empty `Info` and no error when none is registered and the resolution's error when the registered one cannot be built
