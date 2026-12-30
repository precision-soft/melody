# VALIDATION

The [`validation`](../../validation) package provides tag-driven struct validation using registered constraints.

## Scope

- Package: [`validation/`](../../validation)
- Subpackage: [`validation/contract/`](../../validation/contract)

## Subpackages

- [`validation/contract`](../../validation/contract)\
  Public contracts for constraints and validation errors.

## Responsibilities

- Provide the [`Validator`](../../validation/validator.go) type that validates exported struct fields based on the `validate` tag.
- Provide built-in constraints (for example `notBlank`, `email`, `min`, `max`, `regex`, `greaterThan`, `lessThan`, `notEmpty`).
- Provide a standard `ValidationError` implementation and an aggregate error type (`ValidationErrors`).
- Provide container helpers to resolve a validator instance.

## Container integration

The package defines the validator service id:

- [`ServiceValidator`](../../validation/const.go) (`"service.validator"`)

Resolution helpers are documented alongside the userland API in the [Container access](#container-access-validation) section.

## Usage

The example below validates a struct using `validate` tags. Constraints are comma-separated. Constraints with parameters use `name(key=value)`. The parser accepts a second spelling, `name=value`, which fills the single parameter `value` — `regex=^[a-z]+$` is the usual one — so a one-parameter constraint has two equivalent forms.

```go
package main

import (
    "fmt"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/validation"
)

type CreateUserInput struct {
    Email string `json:"email" validate:"notBlank,email"`
    Name  string `json:"name" validate:"notBlank,min(value=3),max(value=64)"`
    Age   int    `json:"age" validate:"greaterThan(value=0),lessThan(value=131)"`
}

func validateInput(runtimeInstance containercontract.Runtime, input CreateUserInput) error {
    validator := validation.ValidatorMustFromRuntime(runtimeInstance)

    validationErr := validator.Validate(runtimeInstance, input, validation.ValidateOptions{})
    if nil == validationErr {
        return nil
    }

    errors, ok := validationErr.(validation.ValidationErrors)
    if false == ok {
        return validationErr
    }

    for _, item := range errors {
        fmt.Printf("%s: %s (%s)\n", item.Field(), item.Message(), item.Code())
    }

    return validationErr
}
```

## Footguns & caveats

- Only exported struct fields are validated.
- `json:"name"` influences the error field name when a non-empty JSON name is present.
- Built with Go 1.27, a field under the `embed` option of a json tag is walked as `encoding/json` reads it: the members of an embedded struct or map are named under the parent, without the field's name, and the field's own `validate` tag reports under its Go name.
- `validate:"-"` disables validation for a field.
- A struct whose **promoted JSON codec is `time.Time`'s** is skipped: such a value is an RFC 3339 string on the wire, `encoding/json` hands a body like that to the embedded time and populates nothing else, so no constraint declared inside the struct could be satisfied by any payload and enforcing one would reject every body the type is able to decode ([`promotesValidationTimeCodec`](../../validation/validator.go)). The `openapi` mirror advertises the same value as a `date-time` string with no properties, so the two agree. A tag on the **field holding** such a struct still applies. The promoted codec is resolved by Go's own selector rule — shallowest embedding depth wins, a tie promotes nothing — so a shallower marshaler embed that writes an object leaves the struct validated as the object it is. The skip also requires the type to refuse an object body — a struct that declares its own `UnmarshalJSON` accepting an object keeps its constraints enforced, since what a body can populate is
  decided by the unmarshaler, not by the marshaler the spec advertises.
- `min`/`max` are **string rune-count** constraints (`MinLength`/`MaxLength`), not numeric range and not byte length. They operate on string fields only: a field of any other type answers `ruleTypeMismatch`, and a value of another type in an interface-typed field `value must be a string`; a string of multi-byte runes therefore passes a `max` its byte length exceeds, so a byte-denominated downstream limit (a `VARCHAR` sized in bytes) needs its own headroom. Use `greaterThan`/`lessThan` for a numeric range (as the `Age` field above does) and `notEmpty` for collections. A negative bound is refused on **both** doors: the tag door answers `min length parameter must not be negative` and fails the rule closed, and `NewMinLength`/`NewMaxLength` panic — a length is never negative, so a negative bound is a declaration mistake, and the constraints it used to build accepted every value in silence (`min`) or refused every value with a message naming an impossible limit (`max`).
- The string-form constraints — `regex`, `email`, `alpha`, `alphanumeric`, `numeric`, `notBlank`, `min`, `max` — refuse a value that is not a string. A nil pointer and the empty string still pass `regex`/`email`/`alpha`/`alphanumeric`/`numeric`, which is what lets them compose with `notBlank` on optional fields; `notBlank` itself rejects a nil pointer, and `min` counts the empty string as zero runes. The numeric comparisons are the opposite: `greaterThan` and `lessThan` **reject** a nil pointer rather than passing it, so an optional `*int` carrying `greaterThan(value=0)` fails on every payload that omits it — pair the comparison with a presence check on the caller's side, or take the field by value.
- `greaterThan`/`lessThan` operate on numeric fields only: a field of any other type answers `ruleTypeMismatch`, and a non-numeric value in an interface-typed field `value must be numeric`; a floating-point `NaN` is rejected rather than silently passing the bound (`NaN` compares false against every threshold), and a refused `NaN` or infinity is carried in the error's `actual` as its text (`NaN`, `+Inf`, `-Inf`), which the JSON encoder takes where it refuses the number, so the refusal's body still encodes. The bound is an integer in its entirety: a fractional, suffixed or otherwise non-integer bound (`value=1.5`, `value=1e3`) fails the constraint's construction and the rule reports `invalidRuleSyntax` on every value it reaches. The [`openapi`](OPENAPI.md) mirror reads every numeric bound with the same all-or-nothing parse, so the published spec refuses exactly the tags the server refuses — an equivalence held by an executable proof,
  [`openapi/schema_test.go`](../../openapi/schema_test.go), which runs the generated document and this validator against the same values rather than trusting either side's prose. For a **float-typed** field the comparison is exact at every magnitude: the bound is never converted to `float64`, whose rounding above 2^53 misjudged the values adjacent to an unrepresentable bound (a field holding `9007199254740996.0` was refused by `greaterThan` with bound `9007199254740995`, which rounds to `9007199254740996`). The frozen majors keep the converted comparison with the rounding documented; here the value a field holds is judged against the declared number, on every branch.
- A parameterized rule named **without parameters** (`regex`, `max()`, `lessThan`) fails closed with `invalidRuleSyntax` — the registered instance is a template for `WithParameters`, never a fallback configuration. The regex constraint additionally refuses an empty pattern (`regex=`), which would otherwise compile to a match-everything expression. A tag that parses to no rule at all (`validate:","`) is refused the same way. The five parameterized constraints a fresh validator registers — `min`, `max`, `regex`, `greaterThan`, `lessThan` — are registered as zero templates (`&MinLength{}`, …) carrying no bound of their own; the constructors stay for a constraint called directly.
- A rejected rule parameter carries the constraint's own refusal reason under `cause` in the error context, and a tag-syntax error names the comma-separated `part` the parser refused.
- A parameter value is taken as written: a quote is a literal character, never removed and never shielding a comma, so `regex(pattern="ab")` matches the quotes too and `regex(pattern="a,b")` is refused as a parameter without a value. A comma inside a value sits in a `[...]` class, a `{n,m}` quantifier or a `()` group, or is escaped (`\,`).
- A parameter named twice in one rule, `min(value=3,value=8)`, is refused as `invalid validation tag syntax` with the reason `repeated parameter`, never the last one winning.
- A parameter the rule does not read, `min(value=3,max=9)`, is refused as `invalidRuleSyntax` by `Validate` and `VerifyType`, naming the constraint, the parameter and the ones it reads, where it was ignored: the framework's `min`, `max`, `greaterThan` and `lessThan` read `value`, `regex` reads `pattern` or `value`, and refuses both at once. A constraint of the application's own decides in its `WithParameters`.
- The nesting-depth ceiling counts **payload nesting levels**: a struct-field, collection-element or map-value hop costs one of the 64 (`ValidatorConfig.MaxNestingDepth`), the level `encoding/json` counts, while a pointer or an interface holding a value costs none, so a body decoded into `any`, a `[]*T` chain or a `*T` field spends one per JSON level. A pointer or an interface holding another pointer or interface costs one, so a chain of them still reaches the cut.
- A pointer several fields share is validated under **every** path that reaches it, and walked once per depth: the cycle set is scoped to the current path — only an ancestor still on the path can close a cycle — and a memo keyed on the pointer, its type and the depth it is reached at answers a later path with the errors of the first walk re-spelled under the new path. A payload decoded from JSON shares nothing; the memo is for a value the application built, which used to cost 2^N walks on N levels of two-way sharing through pointer fields — the memo keys pointers, so a value shared through slices or maps alone is still walked once per path. A genuinely cyclic value is validated once and then short-circuited on the path that closes it, with no entry naming the cycle; a node that is both shared and on a cycle is memoized as the first path saw it, so the paths its report is spelled under depend on which field reached it first. An error a constraint answers under a field of its own, or as
  an error type of its own, is kept verbatim under every path — "under the walked path" is read in the walk's own grammar (the path, a member `.x` or an element `[i]` of it), so an own field that merely begins with the path's text is verbatim too. The node an own-typed error was raised under is not memoized, since such an error can only be answered under a later path by being re-spelled into the package's type: that node is walked again per path, and the 2^N cost the memo removed returns for exactly that shape — a constraint answering its own error type on a pointer many fields share.
- `NewRegex("")` fails closed the way a pattern that does not compile does: the constraint's `Error` names the empty pattern and `Validate` refuses every non-empty value with `invalidPattern`, so a rule declared with an empty pattern never validates everything in silence; the tag door refuses `regex=` before construction.
- A `validate` tag next to `json:"-"` is never enforced: `encoding/json` cannot populate the field, so enforcing its zero value would reject every request. On the direct `Validate` path — a handler-built DTO — that field is skipped all the same; use a field the payload can spell, or validate it in the handler.
- **Where a custom constraint is registered.** `RegisterConstraint` is a method on the resolved `*Validator`, and no module hook can reach a framework service: the container is built after the module phases, so a hook body that resolves the validator finds an empty container ([`application/contract.Module`](../../application/contract/module.go) says so at the door). Register it where the validator is built: register a validator of the application's own under `validation.ServiceValidator`, from a module's `RegisterServices` or on the application before `Boot()`; the framework then registers none. `CurrencyCode` stands for your own type, which implements [`Constraint`](../../validation/contract/constraint.go):

  ```go
  registrar.RegisterService(
      validation.ServiceValidator,
      func(resolver containercontract.Resolver) (*validation.Validator, error) {
          validator := validation.NewValidator(validation.ValidatorConfig{})
          validator.RegisterConstraint("currencyCode", &CurrencyCode{})

          return validator, nil
      },
      container.RegisterOptions{},
  )
  ```

  `Boot()` reads the tags of every declared request type against that validator, so a constraint registered after `Boot()`, or by another service's provider, is an unknown rule there and refuses the boot. Registering between `Boot()` and `Run()` serves only types no route declares. Registering after `Boot()` is safe for concurrency — the registry is guarded by a mutex — but it is not safe *after serving starts*: a request validating against a rule name that is registered mid-flight sees one answer before and another after. Register everything where the validator is built.

## Userland API

### Contracts (`validation/contract`)

#### Types

- **Constraint** (`validation/contract.Constraint`)\
  Implementations validate a single field value: `Validate(validationContext ValidationContext, value any) ValidationError`.

- **ValidationContext** (`validation/contract.ValidationContext`) ([`validation/contract/constraint.go`](../../validation/contract/constraint.go))\
  What a constraint is told about the value it judges: `Runtime`, the runtime handed to `Validator.Validate`; `Field`, the path from the validated root, as the error reports it (`items[2].name`); `Owner`, the struct that holds the field, as a value, the immediate struct of a nested one and the promoting struct of a promoted field, nil for a struct reached through an unexported field. A cross-field rule reads its sibling off `Owner`: a `passwordConfirmation` constraint asserts `Owner.(SignUpInput)` and compares `Password`.

- **ValidationError** (`validation/contract.ValidationError`)\
  A typed error describing a single validation failure.

- **DeclarationReporter** (`validation/contract.DeclarationReporter`) ([`validation/contract/constraint.go`](../../validation/contract/constraint.go))\
  Optional, beside `Constraint`: `DeclarationError() error` answers a fault of the constraint's declaration its `Validate` reports only per value, nil when it is sound. `VerifyType` refuses a type whose tag builds a constraint answering one. `Regex` implements it with the compile error of its pattern; its request-time `invalidPattern` is unchanged.

- **ParameterizedConstraint** (`validation/contract.ParameterizedConstraint`) ([`validation/contract/constraint.go`](../../validation/contract/constraint.go))\
  What a constraint implements to accept tag parameters such as `min(value=2)`. `WithParameters` answers a NEW constraint configured from them and must not mutate the receiver; a rule whose parameters cannot be consumed fails closed, and so does a rule that names a parameterized constraint without parameters — the registered instance is a template for `WithParameters`, never a fallback configuration. The returned constraint is shared for the process across every request, so it is immutable and does not retain the parameters map; `WithParameters` may run concurrently for the same parameters with one result kept, so it has no side effects and is a pure function of its parameters, since refusals are memoized like successes. The validator's registry of named constraints is read and written under a lock, so a constraint registered while values are validated is safe, and a constraint a parameterized rule built is kept for the life of the validator, since a registered name never changes
  constraint.

### Types

- **validation.Validator**\
  Tag-driven validator that can register constraints.
    - [`Validate(runtimeInstance containercontract.Runtime, data any, options ValidateOptions) error`](../../validation/validator.go) — the door, [`ValidateOptions`](../../validation/validator.go) empty on purpose, so a per-call value can be added after the tag as a field: it answers `ValidationErrors` when a field fails and nil when none does; a nil runtime, a typed nil and one carrying no context are refused with "the runtime is nil or carries no context"
    - [`VerifyType(targetType reflect.Type) error`](../../validation/validator.go) — reads the tags of the fields `Validate` walks for a value of the type (the same field selection), through pointers, sequences, map values and embeds, each type once, an interface member not followed; a tag that does not parse, an unknown rule, a parameter set the constraint refuses, a constraint answering a `DeclarationError` and a rule of the framework's that no value of the field's type but null can pass (`ruleTypeMismatch`) are each a fault, coded as `Validate` codes it. It answers nil for a sound type and for nil, else one `*exception.Error` wrapping [`ErrTypeDeclarationRefused`](../../validation/validator.go), its context `type` and `faults` (`field`, `tag`, `rule`, `code`, `cause`, sorted by field, a sequence or map member spelled `[]`, at most 50 with `faultCount` past them). Pure: no runtime, no I/O; a constraint registered after the call is not seen

- **validation.ValidationError**\
  Default `validation/contract.ValidationError` implementation.
    - [`ToExceptionError() error`](../../validation/error.go) — the same failure as an `exception.Error` carrying `field` and `code` in its loggable context, and the field's own context map under `context`

- **validation.ValidationErrors**\
  Slice of validation errors returned as `error` by `Validator.Validate`. `Error()` flattens the messages into one sorted string; `MarshalJSON` renders the collection as the array it is, each element through its own marshaler, which is what lets a log record carry the same per-field structure the http response body carries.
    - [`HasErrors() bool`](../../validation/error.go)

### Constructors

- [`validation.NewValidator(config ValidatorConfig)`](../../validation/validator.go) — [`ValidatorConfig`](../../validation/validator.go) holds the bounds of one answer, each a `bound.Count`, at least 1 and unlimited refused since each bounds what a client chooses: `MaxErrors` 1,000, `MaxRenderedPathLength` 256 bytes, `MaxAnswerBytes` 512 KiB, `MaxNestingDepth` 64, at most 10,000, the nesting `encoding/json` decodes, and `MaxRenderedMapKeyLength` 128 bytes, each the default when left out; a field outside its rule is refused with a panic naming it, and 0 is below the minimum where it used to take the default
- [`validation.NewValidationError(field, message, code string, context map[string]any)`](../../validation/error.go)

### Registration

- [`(*Validator).RegisterConstraint(name string, constraint validationcontract.Constraint)`](../../validation/validator.go) — adds a constraint under the name a `validate` tag spells. It refuses an empty or untrimmed name, a nil constraint, and a **name already taken** — all four with a panic, since all four are declaration mistakes. The last means a name is claimed once: a builtin cannot be replaced by registering over it, so a custom rule needs a name of its own. A parameterized constraint is registered as a **template**: the registered instance is never used as a fallback configuration, only as the receiver of `WithParameters`. See the footgun above for *when* to call it.

### Container access (validation)

- [`const ServiceValidator`](../../validation/const.go)
- [`ValidatorMustFromRuntime(runtimeInstance containercontract.Runtime)`](../../validation/service_resolver.go)
- [`ValidatorMustFromResolver(ctx context.Context, resolver containercontract.Resolver)`](../../validation/service_resolver.go)
- [`ValidatorFromRuntime(runtimeInstance containercontract.Runtime) (*Validator, error)`](../../validation/service_resolver.go) — answers the resolution's error when the validator cannot be resolved, a typed nil included
- [`ValidatorFromResolver(ctx context.Context, resolver containercontract.Resolver) (*Validator, error)`](../../validation/service_resolver.go) — the same from a resolver

### Constants

- Constraints: [`ConstraintNotBlank`, `ConstraintEmail`, `ConstraintMinLength`, `ConstraintMaxLength`, `ConstraintRegex`, `ConstraintNumeric`, `ConstraintAlpha`, `ConstraintAlphanumeric`, `ConstraintGreaterThan`, `ConstraintLessThan`, `ConstraintNotEmpty`](../../validation)
- Error codes (core): [`ErrorInvalidRuleSyntax`, `ErrorUnknownRule`, `ErrorNestingDepthExceeded`, `ErrorRuleTypeMismatch`](../../validation/const.go) and [`ErrorLimitExceededCode`](../../validation/validator.go), the code of the entry that closes an answer cut at `ValidatorConfig.MaxErrors` or `MaxAnswerBytes`. `ErrorNestingDepthExceeded` is reported against a field nested deeper than the ceiling recursive validation walks, `ValidatorConfig.MaxNestingDepth`, 64 when left out, and only when that field's type could carry a `validate` tag at all — an interface-typed member counts as one, its dynamic type being unknowable statically. A sequence or a map whose members the ceiling truncates is reported once, under the path of the sequence or the map, since the client chooses how many members it holds; a struct field is reported under its own path, one entry per truncated field, and members that are all null or empty report nothing
- **Error budget.** One `Validate` call collects at most `ValidatorConfig.MaxErrors` errors, 1,000 when left out, whichever door produced them: a rule, an unknown rule or a tag the parser refuses, the depth cut, a shared pointer answered from the memo. The walk stops at the first error past the budget — no further member is descended into and no further rule runs — and the answer closes with one more entry under the root field `""`, message `validation stopped after the maximum number of errors`, code `errorLimitExceeded` (`validation.ErrorLimitExceededCode`), context `{"maxErrors": 1000, "maxAnswerBytes": 524288}`. An answer of exactly 1,000 errors carries no closing entry; an answer that carries it is never empty, so the value is still refused A map's entries are walked in key order (strings, numbers and booleans by value, an interface key by what it holds), so the cut keeps the same entries for the same body on every call.
- **Answer size.** The path one entry spells is bounded at 256 bytes: a longer path is cut at its HEAD and opened by `...(truncated)`, so the tail, the member nearest the error, stays readable, and 1,000 entries spell at most about 270 KB of path whatever the document. The paths and messages of one answer together are bounded at 512 KiB, which an ordinary answer, even one cut at 1,000 entries, never reaches; an application constraint answering long messages can, and the answer then closes with the same `errorLimitExceeded` entry, whose message reads `validation stopped after the maximum size of the answer`. The walk stops there as it does at the count. A constraint's own error type is counted with its path whole and is not cut. The bounds are the defaults of [`ValidatorConfig`](../../validation/validator.go); a validator built under others is registered over the framework's.
- **Rule-declaration faults.** `ErrorUnknownRule`, `ErrorInvalidRuleSyntax`, `ErrorRuleTypeMismatch` and `ConstraintRegexErrorInvalidPattern` blame the DECLARATION, not the submitted value: a rule the registry does not know, a parameter set the constraint refuses, a tag the parser cannot read, a rule the field's type cannot pass, a pattern that does not compile. None of them is reachable from any input a client can send — the struct tag is what is wrong, and it is wrong for every request that route will ever serve. They stay field errors with the codes above, because the validator fails closed on a rule it cannot honour rather than passing the value; what changes is who hears about them. [`IsRuleWiringErrorCode`](../../validation/error.go) names the four, [`ValidationErrors.HasRuleWiringError`](../../validation/error.go) answers whether a collection carries one, and [`ValidationErrors.WithoutRuleWiringContext`](../../validation/error.go) projects the collection onto what a client may
  see. The http error path uses all three functions: a 4xx carrying one of these codes is recorded at **error** rather than the warning a deliberate 4xx earns — the deliberation is exactly what is missing — and the internal context of those entries (`rule`, `parameters`, `cause`, which name the developer's own typo and the constraint's reason) stays in the record and is stripped from the response body. Every other entry keeps its context in both places, so the bounds a numeric constraint reports still reach the client that has to correct its request. For a **declared** request type the same faults are found at boot: a route that declares its body type (`RouteOptions.RequestType`, or `http.HandleJson`, or the openapi descriptor's `RequestType` of a named route) has the type read by [`(*Validator).VerifyType`](../../validation/validator.go) against the application's validator, in every mode, and a tag no value can pass refuses the boot with `a route's request type declares a validate tag
  no value can pass`, naming each route and type, every fault under the cause. There is no switch: such a field accepted null at most, or an empty string under a pattern that does not compile. A type bound by hand (`JsonHandler` without a declaration, `BindJsonAndValidate`) is still found by the first request; its one-line unit test is `if err := validation.NewValidator(validation.ValidatorConfig{}).VerifyType(reflect.TypeFor[CreateRequest]()); nil != err { t.Fatal(err) }`, over the validator the application builds when it registers constraints of its own.
- **A rule the field's type cannot pass.** `ErrorRuleTypeMismatch` is answered for a framework rule that no value of the field's type but null can pass: a string rule (`notBlank`, `email`, `min`, `max`, `regex`, `numeric`, `alpha`, `alphanumeric`) on a type whose kind is not a string, `notBlank` on a `*time.Time` among them; `notEmpty` on anything but a string, an array that holds an element, a slice or a map; `greaterThan` and `lessThan` on a type that is not a number, or with a bound that leaves the integer type no value, `greaterThan=255` on a `uint8` or `lessThan=0` on a `uint`. Pointers are read through and a named type is judged by its kind. `VerifyType` refuses the declaration. `Validate` answers the code, `rule` and `cause` in its context, only for a value the rule refused, so a null that `max=5` on a `*int` passes still passes. An interface-typed field and a constraint of the application's own are not judged.
- Error codes (per-constraint):
    - `notBlank`: [`ConstraintNotBlankErrorIsBlank`](../../validation/constraint_not_blank.go)
    - `email`: [`ConstraintEmailErrorInvalidEmail`](../../validation/constraint_email.go)
    - `min`: [`ConstraintMinLengthErrorInsufficientLength`](../../validation/constraint_min_length.go)
    - `max`: [`ConstraintMaxLengthErrorTooLong`](../../validation/constraint_max_length.go)
    - `regex`: [`ConstraintRegexErrorInvalidPattern`, `ConstraintRegexErrorMismatch`](../../validation/constraint_regex.go)
    - `numeric`: [`ConstraintNumericErrorNotNumeric`](../../validation/constraint_numeric.go)
    - `alpha`: [`ConstraintAlphaErrorNotAlpha`](../../validation/constraint_alpha.go)
    - `alphanumeric`: [`ConstraintAlphanumericErrorNotAlphanumeric`](../../validation/constraint_alphanumeric.go)
    - `greaterThan`: [`ConstraintGreaterThanErrorSmallerThan`, `ConstraintGreaterThanErrorNotNumeric`](../../validation/constraint_greater_than.go)
    - `lessThan`: [`ConstraintLessThanErrorGreaterThan`, `ConstraintLessThanErrorNotNumeric`](../../validation/constraint_less_than.go)
    - `notEmpty`: [`ConstraintNotEmptyErrorEmpty`](../../validation/constraint_not_empty.go)

### Constraint implementations

- [`NotBlank`](../../validation/constraint_not_blank.go)
- [`Email`](../../validation/constraint_email.go)
- [`Numeric`](../../validation/constraint_numeric.go)
- [`Alpha`](../../validation/constraint_alpha.go)
- [`Alphanumeric`](../../validation/constraint_alphanumeric.go)
- [`NewMinLength(value int)` / `MinLength`](../../validation/constraint_min_length.go)
- [`NewMaxLength(value int)` / `MaxLength`](../../validation/constraint_max_length.go)
- [`NewRegex(pattern string)` / `Regex`](../../validation/constraint_regex.go)
- [`NewGreaterThan(min int)` / `GreaterThan`](../../validation/constraint_greater_than.go)
- [`NewLessThan(max int)` / `LessThan`](../../validation/constraint_less_than.go)
- [`NewNotEmpty()` / `NotEmpty`](../../validation/constraint_not_empty.go)
