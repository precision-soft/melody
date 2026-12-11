package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* AccessDecisionManager decides whether a token holds the attributes for a subject; see .documentation/package/SECURITY.md. */
type AccessDecisionManager interface {
    DecideAll(runtimeInstance containercontract.Runtime, token Token, attributes []string, subject any) error

    DecideAny(runtimeInstance containercontract.Runtime, token Token, attributes []string, subject any) error
}
