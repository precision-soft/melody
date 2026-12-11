package audit

import (
    "context"

    "github.com/precision-soft/melody/v4/exception"
)

type actorContextKey struct{}

/* WithActor answers a context carrying the actor; a nil parent is refused by name, as context.WithValue would panic on it */
func WithActor(ctx context.Context, actor string) context.Context {
    if nil == ctx {
        exception.Panic(exception.NewError("audit actor parent context is nil", map[string]any{"argument": "ctx"}, nil))
    }

    return context.WithValue(ctx, actorContextKey{}, actor)
}

/* ActorFromContext answers the actor the context carries, and an empty one for a context carrying none, a nil one included */
func ActorFromContext(ctx context.Context) string {
    if nil == ctx {
        return ""
    }

    actor, _ := ctx.Value(actorContextKey{}).(string)
    return actor
}
