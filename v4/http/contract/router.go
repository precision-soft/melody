package contract

/* Router resolves a request to the handler registered for it, its registration doors boot-only. */
type Router interface {
    RouteHandler

    RouteDefinitions() []RouteDefinition

    RouteDefinition(routeName string) (RouteDefinition, bool)

    Match(method string, path string, host string, scheme string) (*MatchResult, bool)

    Group(groupConfig GroupConfig) RouteGroup
}

type MatchResult struct {
    Handler         Handler
    Parameters      map[string]string
    RouteAttributes map[string]any
}

/* RouteHandler is the registration surface of a router and of its groups; see .documentation/package/HTTP.md. */
type RouteHandler interface {
    /* Handle registers handler for pattern with what the options declare: a name, the methods, every method when they are empty, and the rest of RouteOptions. */
    Handle(pattern string, handler Handler, options RouteOptions)
}
