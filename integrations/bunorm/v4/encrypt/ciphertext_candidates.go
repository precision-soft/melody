package encrypt

/* CiphertextCandidatesFor answers the right-hand side of an equality lookup on the deterministic column of R; see the README. */
func CiphertextCandidatesFor[R CipherReference](plaintext string) ([][]byte, error) {
    cipherInstance, binding, resolveErr := referenceColumn[R]()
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
