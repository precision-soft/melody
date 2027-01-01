package internal

import (
    "context"

    "github.com/precision-soft/melody/v4/exception"
)

const cancellationChainLimit = 256

/* a Canceled in the chain alone may come from a storage's own lifecycle, so the request's context must have ended by cancellation too, and by one the application gave no cause of its own; any other cause in the chain, a refused dial or a network timeout say, is the platform's failure whether or not the client left */
func IsClientHangup(requestContext context.Context, err error) bool {
    if nil == requestContext || context.Canceled != context.Cause(requestContext) {
        return false
    }

    return true == endsOnlyInCancellation(err)
}

/* a link that panics, a typed nil say, answers false */
func endsOnlyInCancellation(err error) (onlyCancellation bool) {
    defer func() {
        if nil != recover() {
            onlyCancellation = false
        }
    }()

    found := false
    pending := []error{err}

    for walked := 0; 0 < len(pending); walked++ {
        if cancellationChainLimit <= walked {
            return false
        }

        link := pending[len(pending)-1]
        pending = pending[:len(pending)-1]

        causes := []error{}
        switch wrapper := link.(type) {
        case interface{ Unwrap() error }:
            causes = append(causes, wrapper.Unwrap())
        case interface{ Unwrap() []error }:
            causes = wrapper.Unwrap()
        }

        isLeaf := true
        for _, cause := range causes {
            if nil != cause {
                isLeaf = false
                pending = append(pending, cause)
            }
        }

        if false == isLeaf {
            continue
        }

        if nil == link || false == exception.ChainIs(link, context.Canceled) {
            return false
        }

        found = true
    }

    return found
}
