/* Package shareddial runs a write again when another caller's cancelled dial failed it. The client dials a pipeline connection under the first caller's context and hands that dial's failure to every caller waiting for it, before any of their commands is sent; it retries the reads itself and never the writes. */
package shareddial

import (
    "context"
    "maps"

    "github.com/precision-soft/melody/v3/exception"
    "github.com/redis/rueidis"
)

/* attempts bounds how often one call is run while other callers' cancelled dials keep failing it */
const attempts = 4

/* Result answers what call answers, run again while it fails with a cancellation callContext did not have. The call builds its command, since the client recycles one it has sent. */
func Result(callContext context.Context, call func() rueidis.RedisResult) rueidis.RedisResult {
    result := call()
    for attempt := 1; attempts > attempt && true == cancelledByAnother(callContext, result.Error()); attempt++ {
        result = call()
    }

    return result
}

/* KeyErrors is Result for a call over several keys, which answers one error per failed key; only the keys the cancellation failed are run again, since the others may have been written. */
func KeyErrors(callContext context.Context, keys []string, call func(keys []string) map[string]error) map[string]error {
    keyErrors := call(keys)
    for attempt := 1; attempts > attempt; attempt++ {
        cancelledKeys := keysCancelledByAnother(callContext, keys, keyErrors)
        if 0 == len(cancelledKeys) {
            break
        }

        for _, key := range cancelledKeys {
            delete(keyErrors, key)
        }

        maps.Copy(keyErrors, call(cancelledKeys))
    }

    return keyErrors
}

func keysCancelledByAnother(callContext context.Context, keys []string, keyErrors map[string]error) []string {
    cancelledKeys := make([]string, 0)
    for _, key := range keys {
        if true == cancelledByAnother(callContext, keyErrors[key]) {
            cancelledKeys = append(cancelledKeys, key)
        }
    }

    return cancelledKeys
}

func cancelledByAnother(callContext context.Context, callErr error) bool {
    return true == exception.ChainIs(callErr, context.Canceled) && nil == callContext.Err()
}
