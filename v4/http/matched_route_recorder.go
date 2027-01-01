package http

import (
    "context"
    "sync/atomic"
)

type matchedRouteRecorderContextKey struct{}

/* MatchedRouteRecorder receives the pattern of the route the http kernel matched, for a wrapper around the kernel's nethttp.Handler that runs before routing. */
type MatchedRouteRecorder struct {
    pattern atomic.Pointer[string]
}

/* Pattern is the matched route's pattern, empty until the kernel matched one: a 405, an automatically answered OPTIONS, a refused path and a path no route claims leave it empty. */
func (instance *MatchedRouteRecorder) Pattern() string {
    pattern := instance.pattern.Load()
    if nil == pattern {
        return ""
    }

    return *pattern
}

/* WithMatchedRouteRecorder answers the recorder parent already carries, so every wrapper of one request reads the same pattern, or a context carrying a fresh one; the kernel writes the first route it matches before the kernel.request listeners run. */
func WithMatchedRouteRecorder(parent context.Context) (context.Context, *MatchedRouteRecorder) {
    if recorder := matchedRouteRecorderFromContext(parent); nil != recorder {
        return parent, recorder
    }

    recorder := &MatchedRouteRecorder{}

    return context.WithValue(parent, matchedRouteRecorderContextKey{}, recorder), recorder
}

func matchedRouteRecorderFromContext(requestContext context.Context) *MatchedRouteRecorder {
    recorder, _ := requestContext.Value(matchedRouteRecorderContextKey{}).(*MatchedRouteRecorder)

    return recorder
}

/* the first pattern wins, so a request the application re-enters the kernel with keeps the outer route */
func recordMatchedRoutePattern(requestContext context.Context, pattern string) {
    recorder := matchedRouteRecorderFromContext(requestContext)
    if nil == recorder || "" == pattern {
        return
    }

    recorder.pattern.CompareAndSwap(nil, &pattern)
}
