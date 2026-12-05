package rueidis

import (
    "context"
    "errors"
    "strings"

    "github.com/redis/rueidis"
)

/* replies of a store that cannot serve now, beside the ones rueidis tells by IsLoading, IsClusterDown and IsTryAgain */
const (
    readOnlyReplyPrefix   = "READONLY"
    masterDownReplyPrefix = "MASTERDOWN"
)

/* storeCouldNotAnswer tells an outage from an answer: a reply the store gave, a reply that cannot be read, this process's own closed connection and the caller's own cancellation or deadline are not outages; a store loading, a cluster down, a try-again, a read-only replica and a master down are */
func storeCouldNotAnswer(callerContext context.Context, connection *Connection, cause error) bool {
    if nil != callerContext.Err() || true == deadlinePassed(callerContext) || true == connection.isClosed() || true == rueidis.IsParseErr(cause) {
        return false
    }

    var redisErr *rueidis.RedisError
    if false == errors.As(cause, &redisErr) {
        return true
    }

    if true == redisErr.IsNil() {
        return false
    }

    reply := redisErr.Error()

    return true == redisErr.IsLoading() ||
        true == redisErr.IsClusterDown() ||
        true == redisErr.IsTryAgain() ||
        true == strings.HasPrefix(reply, readOnlyReplyPrefix) ||
        true == strings.HasPrefix(reply, masterDownReplyPrefix)
}
