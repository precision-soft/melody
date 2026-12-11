package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type VoteResult int

const (
    VoteAbstain VoteResult = iota
    VoteDenied
    VoteGranted
)

type Voter interface {
    Supports(attribute string, subject any) bool

    /* Vote decides one attribute through the request's runtime; an error ends the attribute's decision. */
    Vote(runtimeInstance containercontract.Runtime, token Token, attribute string, subject any) (VoteResult, error)
}
