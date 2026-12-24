/* Package shareddial runs a write again when a dial another caller's context ended failed it. The client dials a pipeline connection under the first caller's context and hands that dial's failure to every caller waiting for it, before any of their commands is sent; it retries the reads itself and never the writes. */
package shareddial

import (
    "context"
    "maps"
    "net"
    "os"

    "github.com/precision-soft/melody/v2/exception"
    "github.com/redis/rueidis"
)

/* attempts bounds how often one call is run while other callers' ended dials keep failing it */
const attempts = 4

/* Result answers what call answers, run again while a dial ended by a context other than callContext fails it. The call builds its command, since the client recycles one it has sent. */
func Result(callContext context.Context, call func() rueidis.RedisResult) rueidis.RedisResult {
    result := call()
    for attempt := 1; attempts > attempt && true == undialedByAnother(callContext, result.Error()); attempt++ {
        result = call()
    }

    return result
}

/* KeyErrors is Result for a call over several keys, which answers one error per failed key; only the keys that dial failed are run again, since the others may have been written. */
func KeyErrors(callContext context.Context, keys []string, call func(keys []string) map[string]error) map[string]error {
    keyErrors := call(keys)
    for attempt := 1; attempts > attempt; attempt++ {
        undialedKeys := keysUndialedByAnother(callContext, keys, keyErrors)
        if 0 == len(undialedKeys) {
            break
        }

        for _, key := range undialedKeys {
            delete(keyErrors, key)
        }

        maps.Copy(keyErrors, call(undialedKeys))
    }

    return keyErrors
}

func keysUndialedByAnother(callContext context.Context, keys []string, keyErrors map[string]error) []string {
    undialedKeys := make([]string, 0)
    for _, key := range keys {
        if true == undialedByAnother(callContext, keyErrors[key]) {
            undialedKeys = append(undialedKeys, key)
        }
    }

    return undialedKeys
}

func undialedByAnother(callContext context.Context, callErr error) bool {
    return true == endedByADialsContext(callErr) && nil == callContext.Err()
}

/* endedByADialsContext answers a cancellation, or a deadline that passed while the connection was dialed; a deadline outside a dial is left alone, since the client answers a command it already sent with the same bare error. The dial answers os.ErrDeadlineExceeded when the socket's timer fires before the context's. The dialer's own timeout reads the same and is run again too. */
func endedByADialsContext(callErr error) bool {
    if true == exception.ChainIs(callErr, context.Canceled) {
        return true
    }

    var networkErr *net.OpError

    if false == exception.ChainAs(callErr, &networkErr) || "dial" != networkErr.Op {
        return false
    }

    return true == exception.ChainIs(networkErr, context.DeadlineExceeded) || true == exception.ChainIs(networkErr, os.ErrDeadlineExceeded)
}
