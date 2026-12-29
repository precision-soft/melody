# SECURITY

The [`security`](../../security) package provides Melody’s HTTP security building blocks: firewall matching, request authentication, access control (path-based attributes), and role-based authorization.

## Scope

- Package: [`security/`](../../security)
- Subpackages:
    - [`security/contract/`](../../security/contract)
    - [`security/config/`](../../security/config)

## Subpackages

- [`security/contract`](../../security/contract)\
  Public contracts for firewalls, token sources, access decisions, and handlers.

- [`security/config`](../../security/config)\
  Builder-based configuration and compilation into a runtime-ready `security.CompiledConfiguration`.

## Responsibilities

- Model authentication state via `Token` implementations (`AuthenticatedToken`, `AnonymousToken`).
- Define `Firewall` evaluation by applying `Rule` checks and resolving a request `Token` via a `TokenSource`.
- Provide path-based access control rules (`AccessControlRule`) with deterministic match priority.
- Provide role/attribute authorization via `AccessDecisionManager` and `Voter` implementations.
- Provide event types and standard kernel listeners for:
    - security context resolution (`RegisterKernelSecurityResolutionListener`)
    - access control enforcement (`RegisterKernelAccessControlListener`) — registered as a **required** `kernel.request` listener (via the event package's [`RequiredListenerRegistrar`](../../event/contract/event_dispatcher.go)), so if another listener stops event propagation before it runs, the kernel fails closed rather than letting the request reach the handler with access control silently skipped.

## Configuration

### Compiled configuration

Security is wired through a compiled configuration:

- [`security.CompiledConfiguration`](../../security/compiled_configuration.go)
- [`security.NewCompiledConfiguration`](../../security/compiled_configuration.go)

The `security/config` subpackage provides the user-facing builder and the compilation entry point:

- [`securityconfig.NewBuilder`](../../security/config/security_module.go)
- [`securityconfig.Builder.BuildAndCompile`](../../security/config/security_module.go)
- [`securityconfig.Compile`](../../security/config/compile.go)

### Access control merge strategies

When a firewall defines both global and local access control, `security/config` merges them according to:

- [`securityconfig.AccessControlMergeStrategy`](../../security/config/security_module.go)
    - [`AccessControlMergeLocalFirst`](../../security/config/security_module.go) — `localFirst`
    - [`AccessControlMergeGlobalFirst`](../../security/config/security_module.go) — `globalFirst`
    - [`AccessControlMergeOverrideOnly`](../../security/config/security_module.go) — `overrideOnly`

A firewall that inherits nothing, under `overrideOnly` or with `WithInheritGlobalAccessControl(false)`, and declares no access control of its own **enforces nothing behind it**: the compiled control is empty, no rule matches, and every request reaches its handler. Such a firewall is named in a boot warning; declare `WithAccessControl(security.NewAccessControl())` when the open firewall is meant, which keeps it silent.

## Container integration

The package defines the firewall manager service id:

- [`security.ServiceFirewallManager`](../../security/service_resolver.go) (`"service.security.firewall_manager"`)

Resolution helpers:

- [`FirewallManagerMustFromContainer`](../../security/service_resolver.go)
- [`FirewallManagerFromContainer`](../../security/service_resolver.go)

## Match and authorization semantics

### Security context resolution

If a request matches a configured firewall, Melody always stores a security context in the runtime, even when token resolution fails.

- Kernel listener: [`security.RegisterKernelSecurityResolutionListener`](../../security/security_resolution_listener.go)
- Context type: [`security.SecurityContext`](../../security/security_context.go)
- Token contract: [`securitycontract.Token`](../../security/contract/token.go)
- Token source contract: [`securitycontract.TokenSource`](../../security/contract/token_source.go)

Token resolution outcomes:

- **Authenticated token** when the resolved token returns `true == token.IsAuthenticated()` (for example [`security.AuthenticatedToken`](../../security/authenticated_token.go)).
- **Anonymous token** when resolution returns `nil`, returns an error, or panics (see [`security.AnonymousToken`](../../security/anonymous_token.go)).

Userland code must treat `token.IsAuthenticated()` as the canonical guard for accessing user identity or enforcing roles (or use [`security.IsGranted`](../../security/is_granted.go)).

### Access control matching

`accesscontrol.Control.Match(path)` — reached as `security.AccessControl` too, which aliases it — selects attributes based on the following priority:

1. **Exact match** (`accesscontrol.NewExactRule`)
2. **Prefix match** with **longest prefix wins**: `accesscontrol.NewSegmentPrefixRule` is bounded to a path SEGMENT — `/admin` governs `/admin` and `/admin/panel` but not `/administrator` — while `accesscontrol.NewRawPrefixRule` reaches across the boundary and claims `/administrator` too
3. **Regex match** (`accesscontrol.NewRegexRule`) with **first match wins** (declaration order). The pattern is compiled **unanchored** and tested as a substring of the canonicalized path — `/public` matches `/admin/public-notes` as readily as `/public` — deliberately, mirroring the path regex of other frameworks; a rule meant to name one section must anchor itself: `^/public(/|$)`
4. **Fallback** rule with an empty prefix (only `accesscontrol.NewRawPrefixRule("")` builds one; the segment reach refuses an empty path)

A path no rule claims reaches its handler without an authorization decision: `Match` answers `false`, and the access control listener lets the request through. An application that means to refuse what it did not name declares a final fallback, `accesscontrol.NewRawPrefixRule("", …)` with a role, or a last `^/` regex rule, as the third example application does.

A rule's attributes are a conjunction: the decision manager grants a request only when every attribute of the matched rule is granted, the first refused one refusing it (`DecideAll`), so a rule naming `ROLE_A` and `ROLE_B` admits a caller who holds both, not either, where Symfony's `roles: [ROLE_A, ROLE_B]` reads either. For either-of, give both roles a common one through the role hierarchy (`ROLE_A` and `ROLE_B` each implying `ROLE_REPORTS`) and require that one.

The rule that decided a request is kept on the security context, [`SecurityContext.MatchedRule`](../../security/security_context.go): its `PathPrefix` names an exact or prefix rule, and is empty for a regex rule, which carries no prefix; `RuleIndex` and `Source` name a regex rule instead.

Every rule path begins with a slash: `admin` could never match the canonicalized request path, so the exact, segment and raw constructors refuse it at declaration (`access control rule path must begin with a slash`), and so do `Require` and `AllowAnonymous`. For the same reason a path carrying an empty, `.` or `..` segment, `//admin` or `/x/../admin`, is refused (`access control rule path must be canonical`), since the request path is matched cleaned. A raw prefix rule refuses a trailing slash as well: stored without it, `/api/` would claim `/api-internal`, so the reach is declared instead, a segment prefix rule or the raw prefix without the slash. A `Rule` carries its attributes only when a constructor built it, and `NewControl` refuses the zero `Rule`.

The matcher folds the request path (`//admin`, `/x/../admin`) to its canonical spelling before matching. The fold alone would not be sufficient — the router matches the path as sent — which is why the http kernel refuses a non-canonical request path before anything routes or authorizes it (`requestPathIsCanonical`); the matcher's own fold and trim remain, but they are not a defence on their own: they make the matcher answer for the folded spelling where the router serves the sent one, in either direction — the trimmed `/public ` was answered with the public rule of `/public` while the router carried it to a protected catch-all handler — so a caller consulting `AccessControl` without the kernel's guard must refuse a non-canonical or whitespace-padded path itself. The path the listener hands the matcher, and the one the firewall path matcher reads, is the spelling the router matched — [`RequestPathAsRouted`](../../http/router_utility.go), where an encoded separator stays inside its
segment — not the decoded `URL.Path`: decoded, `/public%2F` read `/public/` and was folded onto the public rule of `/public` while the router served the catch-all handler behind it. This ordering is validated by tests in [`security/access_control_test.go`](../../security/access_control_test.go).

The listener marks the request with [`http.MarkResponsePrivate`](../../http/response_private_mark.go) before the decision when a rule whose attributes are not `PUBLIC_ACCESS` claims the path, or when a firewall covers it and no rule claims it, and the resolution listener marks a request a rule of the firewall's own rules applied to and admitted, so a static file they admit is answered `Cache-Control: private` and a shared cache keeps no copy for another client; a `PUBLIC_ACCESS` path no firewall rule gates and a path outside every firewall that no rule claims stay `public`. A mark that cannot be written, on a custom request with no attributes, is the listener's error, so the request fails rather than serving the file `public`. See [Cache-Control on protected paths](HTTP.md#cache-control-on-protected-paths).

### Role checks

`IsGranted(runtimeInstance, role)` checks for a resolved `SecurityContext` token in the runtime and returns whether the token has the requested role.

- [`IsGranted`](../../security/is_granted.go)

## Usage

The example below demonstrates a typical Melody application flow:

- a module contributes security configuration via `application.SecurityModule`;
- a single firewall matches all `/admin` requests;
- authentication is resolved from an API key header;
- access control requires `ROLE_ADMIN` for `/admin` and allows anonymous access to `/`.

```go
package main

import (
    "errors"

    applicationcontract "github.com/precision-soft/melody/v3/application/contract"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    kernelcontract "github.com/precision-soft/melody/v3/kernel/contract"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    "github.com/precision-soft/melody/v3/security"
    securityconfig "github.com/precision-soft/melody/v3/security/config"
    securitycontract "github.com/precision-soft/melody/v3/security/contract"
)

type apiKeyLoginHandler struct{}

func (instance *apiKeyLoginHandler) Login(
    runtimeInstance runtimecontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LoginInput,
) (*securitycontract.LoginResult, error) {
    _ = runtimeInstance
    _ = request

    if nil == input.Token {
        return nil, errors.New("token is required")
    }

    return &securitycontract.LoginResult{
        Token:    input.Token,
        Response: nil,
    }, nil
}

type apiKeyLogoutHandler struct{}

func (instance *apiKeyLogoutHandler) Logout(
    runtimeInstance runtimecontract.Runtime,
    request httpcontract.Request,
    input securitycontract.LogoutInput,
) (*securitycontract.LogoutResult, error) {
    _ = runtimeInstance
    _ = request
    _ = input

    return &securitycontract.LogoutResult{Response: nil}, nil
}

type adminSecurityModule struct{}

func (instance *adminSecurityModule) Name() string {
    return "example.security"
}

func (instance *adminSecurityModule) Description() string {
    return "example security module"
}

func (instance *adminSecurityModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    _ = kernelInstance
}

func (instance *adminSecurityModule) RegisterSecurity(builder *securityconfig.Builder) {
    matcher := security.NewPathPrefixMatcher("/admin")

    authenticator := security.NewApiKeyHeaderAuthenticator(
        "X-Api-Key",
        "secret",
        "system",
        []string{"ROLE_ADMIN"},
    )

    authenticatorManager := security.NewAuthenticatorManager(
        authenticator,
    )

    tokenSource := security.NewAuthenticatorTokenSource(
        authenticatorManager,
    )

    accessControl := securityconfig.NewAccessControlBuilder().
        Require("/admin", "ROLE_ADMIN").
        AllowAnonymous("/").
        Build()

    roleVoter := security.NewRoleVoter()
    accessDecisionManager := security.NewAccessDecisionManager(
        securitycontract.DecisionStrategyAffirmative,
        roleVoter,
    )

    builder.SetGlobal(
        accessControl,
        nil,
        accessDecisionManager,
        nil,
        nil,
    )

    builder.AddFirewall(
        "admin",
        matcher,
        []securitycontract.Rule{},
        tokenSource,
        "/login",
        "/logout",
        &apiKeyLoginHandler{},
        &apiKeyLogoutHandler{},
        securityconfig.NewFirewallOverrideConfiguration(),
    )
}

var _ applicationcontract.HttpModule = (*adminSecurityModule)(nil)
```

The firewall above is stateful. A stateless one registers under its name through `builder.AddStatelessFirewall(name, matcher, rules, tokenSource, override)`, or through `AddFirewall` with no login or logout paths or handlers and `securityconfig.NewFirewallOverrideConfiguration().WithStateless(true)`. Register one firewall per name: a second registration under a name already declared panics (`security firewall name is already declared`), while two differently named firewalls whose matchers overlap are both accepted, and a request is matched against the first one registered.

### Token authentication (stateless Bearer)

For stateless APIs, [`BearerTokenSource`](../../security/bearer_token_source.go) extracts an `Authorization: Bearer <token>` header and delegates validation to a pluggable [`TokenValidator`](../../security/contract/token_validator.go). Two validators ship in the package:

- [`JwtTokenValidator`](../../security/jwt_token_validator.go) — verifies HS256 JWTs with a shared secret (stdlib only, no external dependency), checks `exp`/`nbf`, and maps the subject and roles claims to [`Claims`](../../security/contract/token_validator.go). The `exp` (expiry) claim is **required by default** — a token without `exp` is rejected unless `JwtConfig{AllowWithoutExpiry: true}` is set, so a missing expiry never silently yields a non-expiring token. Out-of-range or non-finite `exp`/`nbf`/`iat` `NumericDate` values are rejected as malformed rather than saturating on the int64 conversion. A token with an empty, absent, or non-string subject is rejected (it must never authenticate as the empty principal `""`). A future `iat` is accepted by default (RFC 7519 treats `iat` as informational); set `JwtConfig.RejectFutureIssuedAt` to reject it instead. `NewJwtTokenValidatorWithRevocationEpoch` sets it whatever the config says, since the revocation boundary is measured on `iat` and
  a future one would outlive it. A fractional `iat` is read rounded down, so a token issued inside the second a boundary was drawn in is refused by it. The header `typ` must be absent or `JWT` (case-insensitive) — any other type is refused, which is the domain separation from the internal-auth envelope's own `typ` under a shared or reused secret. The validator keeps its own copy of `JwtConfig.Secret`, verifies the time claims against `JwtConfig.Clock` (nil means the system clock; inject a frozen clock in tests), and refuses a negative `RevocationEpochSkew` at construction — a negative allowance would narrow the revocation boundary instead of widening it. Self-contained; no per-request lookup.
- [`OpaqueTokenValidator`](../../security/opaque_token_validator.go) — looks the token up in a [`TokenStore`](../../security/contract/token_store.go), so tokens are revocable (a stored token with an empty subject is rejected). [`InMemoryTokenStore`](../../security/in_memory_token_store.go) ships for tests/dev; the `integrations/rueidis` `NewTokenStore` is a production Redis-backed [`RevocableTokenStore`](../../security/contract/token_store.go) (the `TokenStore` lookup interface plus `Put`/`PutWithTtl`/`Delete`/`DeleteByUser`/`PurgeExpired`), keeping the full revocation surface behind the interface so the firewall wiring is identical. Behind a load balancer use the Redis store: the in-memory store is per-process, so a token issued or revoked on one instance is invisible to the others (revocation would not take effect cluster-wide). A revocation is a boundary, not a walk: [`RevokeBefore`](../../security/contract/token_store.go) publishes one instant for a user, or for one device of a
  user, and every later lookup refuses a token issued before the later of the two. That is what `DeleteByUser` cannot give — it walks the user index with `SSCAN`, which does not promise to return a member added while the walk is in progress, so a token issued during the revocation survives it; treat `DeleteByUser` as cleanup and `RevokeBefore` as the thing that ends sessions. The instant a token is compared against is `Claims.IssuedAt`, stamped by the store on every write, so a token stored before revocation epochs existed carries none and is refused as soon as a boundary exists for its user. Run `PurgeExpired` on a schedule from a single instance (e.g. a cron command) rather than from every instance — Redis expires the token keys natively; the purge only reconciles the user index. `PutWithTtl` on both stores refuses a non-positive ttl — a caller whose computed remaining lifetime has already elapsed fails loudly instead of storing the token forever; `Put` is the deliberate spelling of
  "no expiry". On the in-memory store a revocation boundary is NEVER dropped because its user holds no stored tokens (stateless JWTs are validated against boundaries without ever being stored); boundaries are kept forever by default, and [`WithRevocationEpochRetention`](../../security/in_memory_token_store.go) bounds their life the way the Redis store's option of the same name does. Without a retention its memory grows by one boundary per revoked user and per revoked device for the life of the process, and nothing caps their number, so a long-running process that revokes many distinct users sets a retention no shorter than its longest token lifetime. A store failure during lookup is logged by the bearer source at Error — told apart from the routine Info a bad token earns — because it degrades every bearer of a valid token to anonymous at once. An application's own validator or enricher reaches the same branch by returning its outage through
  [`MarkInfrastructureFailure`](../../security/infrastructure_failure.go); an unmarked error is filed at Info, and [`IsInfrastructureFailure`](../../security/infrastructure_failure.go) reads the mark. Roles enrichment runs only via the bearer source's enricher, not the validator.

A failed or missing token resolves to an anonymous token, so the firewall's entry point decides the response. [`JsonEntryPoint`](../../security/json_entry_point.go) (401) and [`JsonAccessDeniedHandler`](../../security/json_access_denied_handler.go) (403) return JSON instead of redirecting — set them globally for pure-API apps.

```go
func (instance *apiSecurityModule) RegisterSecurity(builder *securityconfig.Builder) {
    validator := security.NewJwtTokenValidator(security.JwtConfig{
        Secret: []byte(jwtSecret),
    })

    builder.SetGlobal(
        accessControl,
        roleHierarchy,
        accessDecisionManager,
        security.NewJsonEntryPoint(),
        security.NewJsonAccessDeniedHandler(),
    )

    builder.AddStatelessFirewall(
        "api",
        security.NewPathPrefixMatcher("/api"),
        []securitycontract.Rule{},
        security.NewBearerTokenSource(validator),
        securityconfig.NewFirewallOverrideConfiguration(),
    )
}
```

The example application wires a stateless `/secure` firewall (`config/security.go`), a protected handler (`handler/secure/me_handler.go`), and a demo JWT minting command (`cli/auth_token_command.go`, `auth:token`). A stateless firewall must be registered before a broader catch-all firewall, since the first matching firewall wins.

#### Resolving roles after validation (enrichment hook)

When the token only carries an opaque scope (e.g. a tenant/application identifier) and the real roles live in a database, implement the generic [`TokenEnricher`](../../security/contract/token_enricher.go) and wire it with [`NewBearerTokenSourceWithEnricher`](../../security/bearer_token_source.go). It runs **after** the signature is validated and turns the token's `Claims.Scope` into the final roles/attributes; it answers claims that carry the `UserIdentifier`, since a token whose final claims name no user is anonymous. The library ships only the interface and the wiring — any tenant- or product-specific resolution lives in your enricher, keeping the security package generic. An enrichment error falls back to an anonymous token (the firewall then decides the response) and is not propagated to the handler; it is logged at Info as a routine rejection, or at Error when its cause chain carries the package's infrastructure mark — the framework's own stores mark a backend that could not
answer, which is the failure that degrades every bearer at once.

The enriched [`AuthenticatedToken`](../../security/authenticated_token.go) carries the resolved `Scope()` and `Attributes()` alongside `Roles()` (both accessors return defensive copies), so attribute-based access control downstream can read the tenant/attribute data the enricher attached — not only the roles.

To feed the enricher, the JWT validator can copy an object claim into `Claims.Scope` via `JwtConfig.ScopeClaim`:

```go
validator := security.NewJwtTokenValidator(security.JwtConfig{
    Secret:     []byte(jwtSecret),
    ScopeClaim: "scope", // copies the `scope` object claim into Claims.Scope
})

// scopeRoleEnricher resolves roles from the token scope (here, a static map;
// in a real app this would be a database lookup keyed by Claims.Scope).
source := security.NewBearerTokenSourceWithEnricher(validator, scopeRoleEnricher{})
```

`Claims` exposes generic `Scope` and `Attributes` maps for this purpose; the library assigns no meaning to their keys.

### Internal service-to-service authentication (HMAC)

For machine-to-machine calls between trusted services, [`HmacTokenSource`](../../security/hmac_token_source.go) verifies an HMAC-signed envelope carried on the `X-Melody-Internal-Auth` header and resolves it to the *calling service* as the principal. The matching client helper is [`HmacEnvelopeSigner`](../../security/hmac_signer.go). The envelope binds the call to its method, path and query string, an issued/expiry window, a single-use nonce, and a hash of the request body, so a captured envelope cannot be replayed against another route, after expiry, twice, or with a tampered body or query. Replay is rejected by a pluggable [`NonceGuard`](../../security/contract/nonce_guard.go) (defaults to an in-process [`MemoryNonceGuard`](../../security/memory_nonce_guard.go); supply a shared guard such as the Redis-backed [`rueidis.NewNonceGuard`](../../../integrations/rueidis/v3/nonce_guard.go) for multi-instance deployments, so a nonce replayed against a different instance is still detected).
The envelope signs under its own header `typ` (`melody-internal`), which the decoder requires and the JWT validator refuses — the structural separation between the two HS256 credentials, so their safety no longer rests on the secrets merely happening to differ. Signer and verifier stamp and measure on injectable clocks (`HmacEnvelopeSignerConfig.Clock`, `HmacTokenSourceConfig.Clock`; nil means the system clock), the verifier hands its clock to the in-process nonce guard it defaults, and a nonce-guard failure is logged at Error — a shared guard's backend going down degrades every internal caller to anonymous at once, and that record is where the incident surfaces, while a forged or expired envelope stays at Info. A query-string mismatch journals the parameter names with every value redacted. The signed path is the spelling the router matched — each segment decoded on its own, a separator encoded inside a segment kept as `%2F`, in upper case whatever case the request line used — so a
caller signs `/files/café` for `/files/caf%C3%A9` and `/files/a%2Fb` for the one-segment resource `a/b`. A request whose segment decodes to a literal `%2F` (sent as `%252F`) is refused: its routed spelling is the encoded separator's, and no envelope can say which of the two resources it names.

Four `HmacTokenSourceConfig` knobs tune the verifier; all are zero-value backwards-compatible. **`MaxFutureExpiry`** caps how far in the future an envelope's expiry may sit (measured from the verifier's clock): the nonce guard remembers each nonce until 30 seconds past its envelope's expiry, so that an instance whose clock is behind refuses it too, and without a cap a holder of a valid secret could mint far-future-expiry envelopes and pin unbounded memory in an in-process guard. Zero (the default) leaves the horizon unbounded; set it (for example a few minutes above the signer's `Ttl`) on multi-instance deployments. **`VerifyBodyBeforeNonce`** selects the order of the body and nonce checks. When `false` (the default) the nonce is consumed before the body is read, so a captured valid envelope can force at most one body buffering — but an on-path party who replays the header with a mutated body burns the nonce and fails the legitimate request as a replay. When `true` the body hash is
verified first, so a body mismatch is rejected without consuming the nonce, at the cost of letting a captured envelope force body buffering until it expires. Flip the configured default per route with the [`HmacVerifyBodyBeforeNonceAttribute`](../../security/hmac_token_source.go) route attribute, or on demand with [`SetHmacVerifyBodyBeforeNonce`](../../security/hmac_token_source.go). **`AcceptUntypedEnvelopes`** admits an envelope that carries no `typ`, for a rolling upgrade: set it on the verifiers first, roll the signers, then clear it; while it is set a JSON web token on this header is refused only on its signature, and a present, wrong `typ` is always refused. The window is removed in v4. **`ServiceIdentity`** binds an envelope to its intended callee: set it to this service's own name and the verifier rejects any envelope whose signed `Audience` (set by the caller via [`HmacEnvelopeSignerConfig.Audience`](../../security/hmac_signer.go)) does not equal it, so a shared caller's
envelope captured en route to one service cannot be replayed against a sibling service that trusts the same caller and serves the same endpoint. Both ends default empty and the audience is then not checked (backward compatible); once the callee sets it, callers must sign a matching audience.

The signed payload optionally carries an **originating actor** (F1) via [`Actor`](../../security/actor.go) / [`AuthenticatedToken.OnBehalfOf()`](../../security/authenticated_token.go), so service B authorizes and audits the call as the upstream user/client that started it, without that user re-authenticating to B. Read it back with [`ActorFromToken`](../../security/actor.go).

**Key-id ↔ app binding (trust model).** Each key id is issued to **exactly one application**. The secret provider ([`NewStaticHmacSecretProvider`](../../security/hmac_secret_provider.go), entries are `HmacKey{App, Secret}`) records that binding, the [`HmacAppRegistry`](../../security/hmac_app_registry.go) maps an app to the roles its verified principal receives, and the verifier **refuses an envelope whose key id is not bound to the app it claims**. This is what stops a holder of one valid secret from claiming a higher-privileged app (and forging an arbitrary actor): a secret is only ever as privileged as the single app its key id is issued to. Because the key id is attacker-visible, the binding only isolates apps when their secret material is distinct, so `NewStaticHmacSecretProvider` rejects the same secret bytes registered under key ids belonging to different apps. The signer fails fast at construction if its current key id is not bound to the app it signs for. Rotate by issuing a
second key id bound to the same app, rolling `CurrentKeyId` to it, then retiring the old key id once every caller has moved.

The embedded actor stays self-asserted: an *authenticated* app is trusted to state who it acts on behalf of, exactly as it is trusted with its own secret. Binding the app identity bounds actor forgery to what each app is already trusted to assert — keep one key id per app and rotate the shared secrets like any other credential.

### Two-factor authentication (TOTP)

The [`security/totp`](../../security/totp) subpackage implements RFC 6238 TOTP with stdlib crypto only: [`GenerateSecret`](../../security/totp/totp.go) returns an unpadded base32 secret, [`Verify`](../../security/totp/totp.go) / [`VerifyAt`](../../security/totp/totp.go) check a code accepting the configured step skew on either side (the zero [`Config`](../../security/totp/totp.go) uses the interoperable defaults: 30-second period, 6 digits, ±1 step), [`OtpauthUri`](../../security/totp/totp.go) builds the `otpauth://` enrollment URI an authenticator app consumes (typically rendered as a QR code, with the former `OtpauthURI` spelling kept as a deprecated alias), and [`GenerateRecoveryCodes`](../../security/totp/totp.go) produces single-use recovery codes formatted `xxxxx-xxxxx` (the caller stores them encrypted and removes each on use).

[`TotpSecondFactorAuthenticator`](../../security/totp_second_factor_authenticator.go) decorates any primary [`Authenticator`](../../security/contract/authenticator.go), so it slots into the existing `AuthenticatorManager` unchanged: when the primary credential is accepted and the user has an enrollment in the application-supplied [`TwoFactorEnrollmentStore`](../../security/contract/two_factor.go), a valid code on the `X-2FA-Code` header (configurable via `CodeHeaderName`) is additionally required. A missing, invalid, or replayed code yields a non-authenticated [`TwoFactorPendingToken`](../../security/two_factor_pending_token.go) — read the awaiting principal with [`PendingUserFromToken`](../../security/two_factor_pending_token.go) to prompt for a code instead of treating the request as anonymous. An invalid or replayed code, or a recovery code the store refused, yields the rejected form ([`NewTwoFactorRejectedToken`](../../security/two_factor_pending_token.go), `SecondFactorRejected()`
true through the optional [`TwoFactorRejection`](../../security/contract/two_factor.go) door): `AuthenticatorTokenSource` dispatches `security.login.failure` for it, carrying `security second factor rejected`, and dispatches nothing for a code not yet supplied, which is the ordinary challenge. A store that does not implement `TwoFactorRecoveryStore` ignores the recovery header, so a recovery code sent to it answers that plain challenge. An accepted code is single-use within its validity window through the same [`NonceGuard`](../../security/contract/nonce_guard.go) contract the HMAC source uses (`ReplayGuard`, defaulting to an in-process guard — supply a shared one for multi-instance deployments). The authenticator verifies through `VerifyAt` on `TotpSecondFactorAuthenticatorConfig.Clock` (nil means the system clock — inject a frozen clock for deterministic tests), and hands the same clock to the in-process replay guard it defaults; the bare `totp.Verify` stays a system-clock
convenience for direct callers.

A **single-use recovery code** can stand in for a TOTP code when the enrollment store also implements the optional [`TwoFactorRecoveryStore`](../../security/contract/two_factor.go) (`RedeemRecoveryCode`): a code supplied on the `X-2FA-Recovery-Code` header (configurable via `RecoveryHeaderName`, deliberately distinct from the TOTP header) is redeemed and **atomically consumed by the store**, so each recovery code authenticates at most once. The store owns the atomicity of the check-and-consume (a transaction or a conditional update) — the authenticator records no replay-guard entry for a recovery code, relying on consumption for single use. A store that does not implement the interface simply leaves recovery unavailable; TOTP verification is unaffected. As with TOTP codes, this authenticator does **not** throttle wrong recovery guesses — front it with the same rate-limiting/lockout layer that protects the primary credential.

```go
secondFactor := security.NewTotpSecondFactorAuthenticator(security.TotpSecondFactorAuthenticatorConfig{
    Primary:     primaryAuthenticator,
    Enrollments: enrollmentStore, // application-owned: FindTotpSecret(runtime, userIdentifier)
                                  // also implement TwoFactorRecoveryStore to accept recovery codes
})

token, authenticateErr := secondFactor.Authenticate(request)

if pendingUser, pending := security.PendingUserFromToken(token); true == pending {
    // primary credential accepted — prompt pendingUser for a TOTP code
}
```

### Impersonation (switch user)

[`ImpersonationTokenSource`](../../security/impersonation_token_source.go) decorates any [`TokenSource`](../../security/contract/token_source.go): when the request carries the `X-Switch-User` header (configurable via `HeaderName`), the inner token is authenticated and holds the switch role (defaults to `securitycontract.RoleAllowedToSwitch`), and the application-supplied [`ImpersonatedUserResolver`](../../security/contract/impersonation.go) resolves the target to an authenticated token, the result is an [`ImpersonationToken`](../../security/impersonation_token.go) whose visible principal (identifier, scope, attributes) is the impersonated user. A request without the header, a caller that is not authenticated, or one without the switch role keeps its own token; once the caller holds the switch role, a resolver error or a target that is unknown or not authenticated answers an anonymous token rather than the caller's broader one, and the denial is logged.

The switch role is read from the inner token's own roles: the role hierarchy the firewall wires into its voters does not reach the source, so an admin who holds `ROLE_ALLOWED_TO_SWITCH` only through the hierarchy is refused unless the same hierarchy is handed to the source as well, through `ImpersonationTokenSourceConfig.RoleHierarchy`.

[`ImpersonationRoleMode`](../../security/impersonation_token.go) selects whose roles the token authorizes with: `RoleModeImpersonated` (the default, zero value) takes on the target's roles for their full context; `RoleModeImpersonator` keeps the admin's own rights while acting in the target's context. In either mode the admin stays readable through [`ImpersonatorFromToken`](../../security/impersonation_token.go) for auditing, and the token's `OnBehalfOf()` encodes both identities into the originating actor — the impersonated user (with the effective roles of the active mode) carrying the admin as its `Impersonator` — so an impersonation started in one service stays auditable in the next (transports round-trip it via `ActorData.Impersonator`). A nested impersonation keeps its chain: the admin who impersonated `a`, then as `a` impersonated `b`, is carried as `b` behind `a` behind the admin.

```go
source := security.NewImpersonationTokenSource(security.ImpersonationTokenSourceConfig{
    Inner:    innerTokenSource,
    Users:    userResolver, // application-owned: ResolveImpersonatedUser(runtime, identifier)
    RoleMode: security.RoleModeImpersonated,
})

if admin, impersonating := security.ImpersonatorFromToken(token); true == impersonating {
    // audit admin.UserIdentifier() acting as token.UserIdentifier()
}
```

### Originating-actor propagation

An [`Actor`](../../security/contract/actor.go) is the originating principal that started an action upstream (for example the human user or client that called service A), distinct from the authenticated transport principal carrying the request now (service B). Actors have an identifier, a type (`ActorTypeUser`, `ActorTypeApiClient`, `ActorTypeSystem`), roles, and attributes. Tokens that can carry one implement [`ActorAware`](../../security/contract/actor.go) — consumers type-assert via [`ActorFromToken`](../../security/actor.go) rather than the core `Token` interface being widened, so existing implementations keep compiling. [`NewAuthenticatedTokenWithActor`](../../security/authenticated_token.go) builds an authenticated token that additionally carries an actor (a nil actor is equivalent to `NewAuthenticatedToken`).

The `Actor` interface does not round-trip through JSON, so transports (JWT claims, the HMAC envelope) encode the serializable [`ActorData`](../../security/contract/actor.go) carrier ([`ActorToData`](../../security/actor.go) / [`NewActorFromData`](../../security/actor.go), also available as `Claims.OriginatingActor`). A nested `ActorData.Impersonator` is rebuilt too, so a propagated impersonation stays readable through [`ActorImpersonating`](../../security/contract/actor.go).

```go
actor := security.NewActor("user-17", securitycontract.ActorTypeUser, []string{"ROLE_USER"}, nil)

token := security.NewAuthenticatedTokenWithActor("service-a", []string{"ROLE_INTERNAL"}, actor)

if originating, present := security.ActorFromToken(token); true == present {
    // authorize/audit as originating.Identifier(), not only the transport principal
}
```

### Session fixation

An application that carries its authenticated identity in the session (rather than in a stateless Bearer token) must **rotate the session id on any privilege change, above all at login**. Otherwise an attacker who can plant a known session id in the victim's browser before authentication — through a fixation vector such as a link, a subdomain-scoped cookie, or an XSS write — holds a cookie that becomes fully authenticated the moment the victim logs in.

[`(*session.Manager).RegenerateSession`](../../session/manager.go) is the defence — the framework manager implements it as [`sessioncontract.SessionRegenerator`](../../session/contract/session_regenerator.go), which a manager held as `sessioncontract.Manager` is asserted to first: it mints a fresh id, carries the current values over, and removes the storage entry the previous id pointed at, so the planted id no longer resolves to anything. Call it in the login handler **before** writing the identity into the session, and republish the returned session on [`RequestAttributeSession`](../../http/request.go) — the response path re-reads that attribute to decide what to save, and a rotation that is not republished fails safe rather than silently reverting: the previous entry is already gone and the rotated-away object is latched cleared, so the response path takes the clearing branch, expires the browser cookie and hands the client a fresh session on its next request. The planted id is
retired either way; what a forgotten republish costs is the identity write, and it shows as a login that logs the user out.

```go
rotated, rotateErr := sessionManager.RegenerateSession(sessionInstance)
if nil != rotateErr {
    return nil, rotateErr
}

request.Attributes().Set(melodyhttp.RequestAttributeSession, rotated)

/* sessionKeyUserId is application-owned; the framework defines no session key for the identity */
rotated.Set(sessionKeyUserId, user.Id())
```

Inside an http handler the two steps above are one call: [`http.RegenerateRequestSession(request)`](../../http/session.go) rotates the id and republishes the rotated session on the request, and the response path saves that session and emits its cookie. Reach for it rather than the manager — rotating without republishing destroys the id the browser holds without ever telling it the new one — and write the identity to the session it returns.

Rotate on the way out too: logout should clear the session ([`Session.Clear`](../../session/session.go)), which deletes the stored entry and expires the browser cookie. See [SESSION](SESSION.md#rotating-the-session-id) for the full contract and its footguns, and the [session cookie](HTTP.md#session-cookie) section for the `Secure`/`SameSite` attributes that keep the rotated cookie from leaking in the first place.

### Boot warnings

A configuration the framework admits but that is very likely a mistake is named once in the configured journal, at `WARNING`, with its name under the `bootWarning` context key and the configuration under `firewall`, `entry` or `configurationKey` (`environmentKey` and `environment` for the environment default); a secret value is never written. What the security declaration holds is written at the http boot, from [`Builder.BootWarnings`](../../security/config/security_module.go); what an application constructs itself is written at that object's first use, the first moment a journal is in its reach. A command never writes the declaration's warnings.

| name                                         | raised for                                                                                                                                    |
|----------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------|
| `security.firewallAccessControlEmpty`        | a firewall compiled with the empty access control the framework built                                                                         |
| `security.firewallPrefixUnreachable`         | a path-prefix firewall whose prefix does not begin with a slash or carries an empty, `.` or `..` segment, so it is never selected (`entry`)   |
| `security.firewallShadowed`                  | a path-prefix firewall an earlier one claims whole (`entry`, `shadowedBy`)                                                                    |
| `security.pathPercentEncoded`                | a declared rule path or firewall prefix holding a percent escape other than `%2F`                                                             |
| `http.static.excludedPathPercentEncoded`     | a static exclusion (`MELODY_STATIC_EXCLUDED_PATHS`) holding a percent escape other than `%2F`, at the http boot (`configurationKey`, `entry`) |
| `security.jwtSecretShort`                    | a `JwtConfig.Secret` under 32 bytes, at the validator's first token                                                                           |
| `security.hmacSecretShort`                   | an `HmacKey.Secret` under 32 bytes, by key id, at the first envelope a token source resolves                                                  |
| `cors.credentialedOriginWithoutScheme`       | an allowed origin without a scheme in a credentialed cors service, at its first request                                                       |
| `http.sessionCookie.sameSiteNoneNeverSecure` | a session cookie policy of `SameSite=None` with `SessionCookieSecureNever`, which every current browser drops, at the kernel's first request  |
| `application.environment.defaulted`          | an http process whose `MELODY_ENV` no `.env` artifact sets, so it boots as `dev` with the debug tooling on                                    |

## Footguns & caveats

- A firewall is selected by the FIRST matcher that matches, and [`NewPathPrefixMatcher`](../../security/matcher.go) compares a string prefix: `/api` claims `/api-admin` and `/apiary` as well as `/api/users`. A firewall declared after one whose prefix begins its own is never selected, so its access control never runs and its requests are resolved and authorized by the earlier firewall: `/api` declared before `/api-admin` serves `/api-admin/users` under the access control of `/api`. Declare the narrower firewall first, end the earlier prefix at a segment boundary (`/api/`), or hold the tree with a global rule. An empty prefix claims every path. The framework names such a firewall in a boot warning.
- A firewall prefix is written canonical, beginning with a slash: the kernel refuses a request path that is not canonical before any firewall is selected, so a prefix like `api`, ` /api`, `/api//users` or `/api/../users` is never selected, and its token source and access control never run. The access control rule constructors refuse such a path; the firewall matcher accepts it, and the framework names the firewall in a boot warning.
- A path is declared the way the router reads it: decoded, with `%2F` for a separator inside a segment. A rule, a firewall prefix or a static exclusion written with another percent escape (`/caf%C3%A9`, `/a%20b`) claims only a resource whose name literally holds the percent sign, never the request the client spells that way; write `/café` and `/a b`. A declared path holding one is named in a boot warning.
- A credentialed CORS service (`AllowCredentials: true`) reads an allowed origin written without a scheme, `example.com` or `*.example.com`, as admitting that host under ANY scheme, `http://` included, so a page served in clear text, or by anyone who can answer for that host on the network path, receives the credentialed answer. Write the scheme out (`https://example.com`, `https://*.example.com`). Such an entry is named in a boot warning at the service's first request.
- An HS256 secret, of [`JwtConfig.Secret`](../../security/jwt_token_validator.go) or of an internal-auth [`HmacKey`](../../security/hmac_secret_provider.go), should be at least 32 random bytes, the length of the hash, as RFC 7518 section 3.2 asks; a shorter one is accepted and named in a boot warning.
- `AccessControl` uses a deterministic match priority: exact match first, then longest prefix match (including segment-prefix rules), then regex rules in the order they were registered, then the empty-prefix fallback. See [`(*Control).Match`](../../security/accesscontrol/control.go).
- Internal-auth HMAC key ids are bound to a single app: do not share one key id (or its secret) across applications — the verifier rejects any envelope whose key id is not bound to its claimed app, and a shared secret would otherwise let one service impersonate another. Supply a shared [`NonceGuard`](../../security/contract/nonce_guard.go) behind a load balancer; the default in-process guard only prevents replay within one instance.
- A session-backed login that does not call [`RegenerateSession`](../../session/manager.go) is vulnerable to **session fixation**: the id the victim arrived with stays valid and authenticated. Rotating is a per-application responsibility — the framework cannot do it for you, because only the login handler knows when the privilege change happens. See [Session fixation](#session-fixation).
- `SecurityContextSetOnRuntime` stores the context in the runtime scope under `security/contract.ServiceSecurityContext`.
- `JwtTokenValidator` requires the `exp` claim by default: a signed token without `exp` is rejected unless you set `JwtConfig{AllowWithoutExpiry: true}`. This differs from RFC 7519, which treats registered claims as optional — so a token that looks valid but omits `exp` resolves to an anonymous token, not an authenticated one.
- [`ApiKeyHeaderAuthenticator`](../../security/api_key_authenticator.go) compares the supplied header against the expected value with [`crypto/subtle.ConstantTimeCompare`](https://pkg.go.dev/crypto/subtle#ConstantTimeCompare) so timing differences do not leak the expected key. A wrong key answers an anonymous token and dispatches `security.login.failure`, as every authenticator does that supported the request and answered no user, so an audit or lockout listener sees a guessed key; with the header present the first supporting authenticator decides, and the next one never runs.

## Userland API

### Contracts (`security/contract`)

#### Types

- [`Rule`](../../security/contract/rule.go)
- [`Matcher`](../../security/contract/matcher.go)
- [`Token`](../../security/contract/token.go)
- [`TokenSource`](../../security/contract/token_source.go)
- [`Authenticator`](../../security/contract/authenticator.go)
- [`TokenValidator`](../../security/contract/token_validator.go)
- [`TokenEnricher`](../../security/contract/token_enricher.go)
- [`Claims`](../../security/contract/token_validator.go)
- [`TokenStore`](../../security/contract/token_store.go)
- [`RevocableTokenStore`](../../security/contract/token_store.go)
- [`RevocationEpochStore`](../../security/contract/token_store.go)
- [`EpochRevocableTokenStore`](../../security/contract/token_store.go)
- [`Firewall`](../../security/contract/firewall.go)
- [`FirewallManager`](../../security/contract/firewall_manager.go)
- [`AccessDecisionManager`](../../security/contract/access_decision_manager.go)
- [`Voter`](../../security/contract/voter.go)
- [`EntryPoint`](../../security/contract/entry_point.go)
- [`AccessDeniedHandler`](../../security/contract/access_denied_handler.go)
- [`LoginHandler`](../../security/contract/login_handler.go)
- [`LogoutHandler`](../../security/contract/logout_handler.go)

#### Constants

- [`ServiceSecurityContext`](../../security/contract/const.go)
- Events: [`EventSecurityAuthorizationGranted`, `EventSecurityAuthorizationDenied`, `EventSecurityLoginSuccess`, `EventSecurityLoginFailure`, `EventSecurityLogoutSuccess`, `EventSecurityLogoutFailure`](../../security/contract/const.go)
- [`AttributePublicAccess`](../../security/contract/const.go)

### Types

- [`accesscontrol.Control`](../../security/accesscontrol/control.go) — carries `Match` and `Rules`; `security.AccessControl` is an alias for it
- [`accesscontrol.Rule`](../../security/accesscontrol/rule.go) — carries `PathPrefix`, `Pattern`, `Attributes` and `Matching`; `security.AccessControlRule` is an alias for it
- [`accesscontrol.Matching`](../../security/accesscontrol/matching.go) — the four reaches a rule can be declared with
- [`accesscontrol.RuleConfig`](../../security/accesscontrol/rule.go)
- [`AccessControl`](../../security/access_control.go) — alias for `accesscontrol.Control`
- [`AccessControlRule`](../../security/access_control.go) — alias for `accesscontrol.Rule`
- [`RoleHierarchy`](../../security/role_hierarchy.go)
- Tokens: [`AnonymousToken`](../../security/anonymous_token.go), [`AuthenticatedToken`](../../security/authenticated_token.go), [`Token`](../../security/token.go)
- Auth: [`ApiKeyHeaderRule`](../../security/rule.go), [`ApiKeyHeaderAuthenticator`](../../security/api_key_authenticator.go), [`AuthenticatorManager`](../../security/authenticator_manager.go), [`AuthenticatorTokenSource`](../../security/token_source.go)
- Token auth: [`BearerTokenSource`](../../security/bearer_token_source.go), [`JwtTokenValidator`](../../security/jwt_token_validator.go), [`JwtConfig`](../../security/jwt_token_validator.go), [`OpaqueTokenValidator`](../../security/opaque_token_validator.go), [`InMemoryTokenStore`](../../security/in_memory_token_store.go), [`JsonEntryPoint`](../../security/json_entry_point.go), [`JsonAccessDeniedHandler`](../../security/json_access_denied_handler.go)
- Matchers: [`PathPrefixMatcher`](../../security/matcher.go) ([`(*PathPrefixMatcher).Prefix()`](../../security/matcher.go) answers the raw prefix)
- Authorization: [`AccessDecisionManager`](../../security/access_decision_manager.go), [`RoleVoter`](../../security/voter.go), [`RoleHierarchyVoter`](../../security/role_hierarchy_voter.go)
- Token source: [`ResolverTokenSource`](../../security/token_source.go)
- Events: [`AuthorizationGrantedEvent`, `AuthorizationDeniedEvent`](../../security/authorization_granted_event.go), [`LoginSuccessEvent`](../../security/login_success_event.go), [`LoginFailureEvent`](../../security/login_failure_event.go), [`LogoutSuccessEvent`](../../security/logout_success_event.go), [`LogoutFailureEvent`](../../security/logout_failure_event.go)
- Configuration: [`CompiledConfiguration`, `CompiledFirewall`](../../security/compiled_configuration.go), [`Source`](../../security/security_context.go), [`FirewallRegistry`](../../security/firewall_registry.go), [`FirewallManager`](../../security/firewall_manager.go)
- Context: [`SecurityContext`](../../security/security_context.go)

### Constructors

- [`NewAccessControl(rules...)`](../../security/access_control.go)
- [`accesscontrol.NewRule(path string, matching Matching, config RuleConfig)`](../../security/accesscontrol/rule.go) — the mode is named at the call site and the zero value is refused
- [`accesscontrol.NewExactRule(path string, config RuleConfig)`](../../security/accesscontrol/rule.go)
- [`accesscontrol.NewSegmentPrefixRule(path string, config RuleConfig)`](../../security/accesscontrol/rule.go) — the path and its descendants under a `/` boundary
- [`accesscontrol.NewRawPrefixRule(path string, config RuleConfig)`](../../security/accesscontrol/rule.go) — every path beginning with the spelling; refuses `PUBLIC_ACCESS`
- [`accesscontrol.NewRegexRule(pattern string, config RuleConfig)`](../../security/accesscontrol/rule.go) — unanchored substring match; a rule meant to name one section anchors itself, and `PUBLIC_ACCESS` is refused unless every branch of the pattern is anchored to the path start
- [`NewAccessControlRule(pathPrefix string, attributes ...string)`](../../security/access_control.go) — deprecated, superseded by `accesscontrol.NewRawPrefixRule`; removed in v4
- [`NewAccessControlRuleWithSegmentPrefix(pathPrefix string, attributes ...string)`](../../security/access_control.go) — deprecated, superseded by `accesscontrol.NewSegmentPrefixRule`; removed in v4
- [`NewAccessControlExactRule(path string, attributes ...string)`](../../security/access_control.go) — deprecated, superseded by `accesscontrol.NewExactRule`; removed in v4
- [`NewAccessControlRegexRule(pattern string, attributes ...string)`](../../security/access_control.go) — deprecated, superseded by `accesscontrol.NewRegexRule`; removed in v4
- [`NewRoleHierarchy(hierarchy map[string][]string)`](../../security/role_hierarchy.go)
- [`NewAnonymousToken()`](../../security/anonymous_token.go)
- [`NewAuthenticatedToken(userIdentifier string, roles []string)`](../../security/authenticated_token.go)
- [`NewToken(user securitycontract.Token)`](../../security/token.go)
- [`NewPathPrefixMatcher(pathPrefix string)`](../../security/matcher.go)
- [`NewApiKeyHeaderRule(matcher securitycontract.Matcher, headerName string, expectedValue string)`](../../security/rule.go)
- [`NewApiKeyHeaderAuthenticator(headerName string, expectedValue string, userId string, roles []string)`](../../security/api_key_authenticator.go)
- [`NewAuthenticatorManager(authenticators ...securitycontract.Authenticator)`](../../security/authenticator_manager.go)
- [`NewAuthenticatorTokenSource(authenticatorManager *AuthenticatorManager)`](../../security/token_source.go)
- [`NewBearerTokenSource(validator securitycontract.TokenValidator)`](../../security/bearer_token_source.go)
- [`NewBearerTokenSourceWithEnricher(validator securitycontract.TokenValidator, enricher securitycontract.TokenEnricher)`](../../security/bearer_token_source.go)
- [`NewJwtTokenValidator(config JwtConfig)`](../../security/jwt_token_validator.go)
- [`NewJwtTokenValidatorWithRevocationEpoch(config JwtConfig, epochStore securitycontract.RevocationEpochStore)`](../../security/jwt_token_validator.go)
- [`NewOpaqueTokenValidator(store securitycontract.TokenStore)`](../../security/opaque_token_validator.go)
- [`NewInMemoryTokenStore()`](../../security/in_memory_token_store.go)
- [`NewInMemoryTokenStoreWithClock(clockInstance clockcontract.Clock)`](../../security/in_memory_token_store.go)
- [`(*InMemoryTokenStore).WithRevocationEpochRetention(retention time.Duration)`](../../security/in_memory_token_store.go)
- [`NewMemoryNonceGuardWithClock(clockInstance clockcontract.Clock)`](../../security/memory_nonce_guard.go)
- [`NewResolverTokenSource(resolver securitycontract.TokenResolver)`](../../security/token_source.go)
- [`NewJsonEntryPoint()`](../../security/json_entry_point.go)
- [`NewJsonAccessDeniedHandler()`](../../security/json_access_denied_handler.go)
- [`NewAccessDecisionManager(strategy securitycontract.DecisionStrategy, voters ...securitycontract.Voter)`](../../security/access_decision_manager.go)
- [`NewAccessDecisionManagerWithVoters(strategy securitycontract.DecisionStrategy, voters []securitycontract.Voter)`](../../security/access_decision_manager.go)
- [`NewRoleVoter()`](../../security/voter.go)
- [`NewRoleHierarchyVoter(roleHierarchy *RoleHierarchy, delegate *RoleVoter)`](../../security/role_hierarchy_voter.go)
- [`NewSecurityContext(firewall *CompiledFirewall, token securitycontract.Token)`](../../security/security_context.go)
- [`NewFirewall(rules ...securitycontract.Rule)`](../../security/firewall.go)
- [`NewFirewallManager(compiledConfiguration *CompiledConfiguration)`](../../security/firewall_manager.go)
- [`NewFirewallRegistry(compiledConfiguration *CompiledConfiguration)`](../../security/firewall_registry.go)
- [`NewCompiledFirewall(...)`](../../security/compiled_configuration.go)
- [`NewCompiledConfiguration(...)`](../../security/compiled_configuration.go)

### Kernel listeners

- [`RegisterKernelSecurityResolutionListener(kernelcontract.Kernel, *FirewallRegistry)`](../../security/security_resolution_listener.go)
- [`RegisterKernelAccessControlListener(kernelcontract.Kernel, *FirewallRegistry)`](../../security/access_control_listener.go)

### Container and runtime helpers

- [`const ServiceFirewallManager`](../../security/service_resolver.go)
- [`FirewallManagerMustFromContainer(containercontract.Container)`](../../security/service_resolver.go)
- [`FirewallManagerFromContainer(containercontract.Container)`](../../security/service_resolver.go)
- [`SecurityContextSetOnRuntime(runtimecontract.Runtime, *SecurityContext)`](../../security/service_resolver.go)
- [`SecurityContextFromRuntime(runtimecontract.Runtime)`](../../security/service_resolver.go)

### Configuration (`security/config`)

- Builder:
    - [`NewBuilder()`](../../security/config/security_module.go)
    - [`(*Builder).SetGlobal(accessControl, roleHierarchy, accessDecisionManager, entryPoint, accessDeniedHandler)`](../../security/config/security_module.go)
    - [`(*Builder).AddFirewall(name, matcher, rules, tokenSource, loginPath, logoutPath, loginHandler, logoutHandler, override)`](../../security/config/security_module.go)
    - [`(*Builder).AddStatefulFirewall(name, matcher, rules, tokenSource, loginPath, logoutPath, loginHandler, logoutHandler, override)`](../../security/config/security_module.go)
    - [`(*Builder).AddStatelessFirewall(name, matcher, rules, tokenSource, override)`](../../security/config/security_module.go)
    - [`(*Builder).BuildAndCompile() *security.CompiledConfiguration`](../../security/config/security_module.go)
    - [`(*Builder).BootWarnings() []BootWarning`](../../security/config/security_module.go) — the hazards the last `BuildAndCompile` found, see [Boot warnings](#boot-warnings); [`BootWarning`](../../security/config/boot_warning.go) carries `Name`, `Message` and `Context`
- Firewall overrides:
    - [`type FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`NewFirewallOverrideConfiguration()`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithStateless(stateless bool) FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithAccessControl(accessControl *security.AccessControl) FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithRoleHierarchy(roleHierarchy *security.RoleHierarchy) FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithAccessDecisionManager(accessDecisionManager securitycontract.AccessDecisionManager) FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithEntryPoint(entryPoint securitycontract.EntryPoint) FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithAccessDeniedHandler(accessDeniedHandler securitycontract.AccessDeniedHandler) FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithMergeStrategy(mergeStrategy AccessControlMergeStrategy) FirewallOverrideConfiguration`](../../security/config/security_module.go)
    - [`(FirewallOverrideConfiguration).WithInheritGlobalAccessControl(inheritGlobalAccessControl bool) FirewallOverrideConfiguration`](../../security/config/security_module.go)
- Access control builder: [`NewAccessControlBuilder()` / `(*AccessControlBuilder).Require(...)` / `(*AccessControlBuilder).AllowAnonymous(...)` / `(*AccessControlBuilder).Build()`](../../security/config/access_control_builder.go)
- Compile: [`Compile(configuration)`](../../security/config/compile.go)
