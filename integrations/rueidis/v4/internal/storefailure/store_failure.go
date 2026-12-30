package storefailure

import (
    "errors"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/redis/rueidis"
)

/* ErrConnectionClosed is the cause of what a connection this process closed answers. */
var ErrConnectionClosed = errors.New("the connection was closed by this process")

/* CallPanic is in the chain of what a call that panicked in this process answers. */
type CallPanic struct {
    cause error
}

/* NewCallPanic keeps cause, what the call panicked with when that is an error, and nil otherwise. */
func NewCallPanic(cause error) *CallPanic {
    return &CallPanic{cause: cause}
}

func (instance *CallPanic) Error() string {
    return "the redis client panicked in this process"
}

func (instance *CallPanic) Unwrap() error {
    return instance.cause
}

/* IsCallPanic is asked before a deadline in the chain is read as the call timeout, since the panic's own cause may be one. */
func IsCallPanic(cause error) bool {
    var callPanic *CallPanic

    return exception.ChainAs(cause, &callPanic)
}

/* replies of a store that cannot serve now, beside the ones rueidis tells by IsLoading, IsClusterDown and IsTryAgain */
const (
    readOnlyReplyPrefix          = "READONLY"
    masterDownReplyPrefix        = "MASTERDOWN"
    persistenceFailedReplyPrefix = "MISCONF"
    tooFewReplicasReplyPrefix    = "NOREPLICAS"
)

/* ParseError is read from a refused conversion and matched without errors.Is, which never returns on a chain whose Unwrap reaches itself */
var ParseError = errors.Unwrap(func() error {
    _, conversionErr := (&rueidis.RedisMessage{}).ToInt64()

    return conversionErr
}())

/* CouldNotAnswer tells an outage from an answer by the failure alone: a reply the store gave, a reply that cannot be read, a client that panicked and this process's own closed connection are not outages; a store loading, a cluster down, a try-again, a read-only replica, a master down and a store refusing writes because it cannot persist or has too few replicas are. The caller judges its own context. */
func CouldNotAnswer(cause error) bool {
    if true == exception.ChainIs(cause, ErrConnectionClosed) || true == exception.ChainIs(cause, ParseError) {
        return false
    }

    if true == IsCallPanic(cause) {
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
        true == strings.HasPrefix(reply, masterDownReplyPrefix) ||
        true == strings.HasPrefix(reply, persistenceFailedReplyPrefix) ||
        true == strings.HasPrefix(reply, tooFewReplicasReplyPrefix)
}
