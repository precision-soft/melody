package encrypt

import (
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun/schema"
)

/* LookupCandidatesFor answers the argument of `column IN (?)` for the deterministic column of R, resolved under the ciphers of the database the query runs over; see the README. */
func LookupCandidatesFor[R CipherReference](plaintext string) schema.QueryAppender {
    return lookupCandidates[R]{plaintext: plaintext}
}

type lookupCandidates[R CipherReference] struct {
    plaintext string
}

func (instance lookupCandidates[R]) AppendQuery(gen schema.QueryGen, buffer []byte) ([]byte, error) {
    candidates, candidatesErr := candidatesUnder[R](columnCipherSourceOf(gen), instance.plaintext)
    if nil != candidatesErr {
        return nil, candidatesErr
    }

    if 0 == len(candidates) {
        return nil, exception.NewError("the cipher answered no candidate for the lookup", nil, nil)
    }

    for index, candidate := range candidates {
        if 0 < index {
            buffer = append(buffer, ", "...)
        }

        buffer = gen.Append(buffer, candidate)
    }

    return buffer, nil
}

/* CiphertextCandidatesFor answers the right-hand side of an equality lookup on the deterministic column of R; see the README. */
func CiphertextCandidatesFor[R CipherReference](plaintext string) ([][]byte, error) {
    return candidatesUnder[R](processCipherSource{}, plaintext)
}

func candidatesUnder[R CipherReference](source cipherSource, plaintext string) ([][]byte, error) {
    cipherInstance, binding, resolveErr := referenceColumn[R](source)
    if nil != resolveErr {
        return nil, resolveErr
    }

    if nil == binding {
        return cipherInstance.CiphertextCandidates(plaintext)
    }

    candidates, boundErr := cipherInstance.(bindingSealer).boundCandidates(plaintext, *binding)
    if nil != boundErr {
        return nil, boundErr
    }

    if true == binding.refuseUnbound {
        return candidates, nil
    }

    unbound, unboundErr := cipherInstance.CiphertextCandidates(plaintext)
    if nil != unboundErr {
        return nil, unboundErr
    }

    return append(candidates, unbound...), nil
}
