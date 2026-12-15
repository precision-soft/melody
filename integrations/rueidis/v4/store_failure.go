package rueidis

import (
    "context"
    "errors"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/redis/rueidis"
)

/* replies of a store that cannot serve now, beside the ones rueidis tells by IsLoading, IsClusterDown and IsTryAgain */
const (
    readOnlyReplyPrefix   = "READONLY"
    masterDownReplyPrefix = "MASTERDOWN"
)

/* read from a refused conversion and matched without errors.Is, which never returns on a chain whose Unwrap reaches itself */
var rueidisParseError = errors.Unwrap(func() error {
    _, conversionErr := (&rueidis.RedisMessage{}).ToInt64()

    return conversionErr
}())

/* storeCouldNotAnswer tells an outage from an answer: a reply the store gave, a reply that cannot be read, this process's own closed connection and the caller's own cancellation or deadline are not outages; a store loading, a cluster down, a try-again, a read-only replica and a master down are */
func storeCouldNotAnswer(callerContext context.Context, connection *Connection, cause error) bool {
    if nil != callerContext.Err() || true == deadlinePassed(callerContext) || (nil != connection && true == connection.isClosed()) || true == exception.ChainIs(cause, rueidisParseError) {
        return false
    }

    var redisErr *rueidis.RedisError
    if false == exception.ChainAs(cause, &redisErr) {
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
