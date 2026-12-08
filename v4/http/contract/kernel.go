package contract

import (
    nethttp "net/http"
)

/* ForwardedHeadersPolicy decides whether forwarded headers from the direct peer are believed; see .documentation/package/HTTP.md. */
type ForwardedHeadersPolicy struct {
    TrustForwardedHeaders bool
    TrustedProxyList      []string
}

/* SessionCookieSecurePolicy decides the Secure attribute of the session cookie; see .documentation/package/HTTP.md. */
type SessionCookieSecurePolicy int

const (
    SessionCookieSecureFromScheme SessionCookieSecurePolicy = iota
    SessionCookieSecureAlways
    SessionCookieSecureNever
)

type SessionCookiePolicy struct {
    /* Name is the session cookie's name, session.DefaultSessionCookieName when left out; a name that is not a cookie token is refused at NewKernel. Two applications sharing a host, or a Domain, need two names, since a cookie ignores the port. */
    Name     string
    Path     string
    Domain   string
    SameSite nethttp.SameSite
    Secure   SessionCookieSecurePolicy
}

/* MethodPolicy decides whether a HEAD request is served by the GET route and whether an unrouted OPTIONS is answered with the computed Allow header. The zero value is the framework's behaviour, both on; each flag turns its half off. */
type MethodPolicy struct {
    HeadFallbackDisabled bool

    AutomaticOptionsDisabled bool
}

/* SessionPolicy decides how the kernel serves the session of a request. The zero value is the framework's behaviour: a storage that cannot answer is an error to whoever reads the session, answered 503 with Retry-After. */
type SessionPolicy struct {
    /* EmptyOnOutage answers a reader an empty session marked unavailable when the storage cannot answer. */
    EmptyOnOutage bool
}
