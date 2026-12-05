package encrypt

import (
    "fmt"
    "reflect"

    "github.com/precision-soft/melody/v4/exception"
)

const maxCipherUnwrapDepth = 8

/* CipherUnwrapper is a Cipher that decorates another one, for metrics, tracing or a tenant switch. Every Encrypt, EncryptDeterministic and Decrypt, the column types' and the Migrator's alike, goes through the decorator; only a value that carries the encryption marker is sealed as data by the package cipher Unwrap leads to, so a decorated package cipher seals such a value instead of refusing it. A nil answer ends the chain; a chain of more than eight links, or one that returns to a cipher already in it, is refused where the cipher is configured and answered by every later seal. */
type CipherUnwrapper interface {
    Unwrap() Cipher
}

func refuseMalformedCipherChain(cipherInstance Cipher, refusalContext map[string]any) {
    _, chainErr := unwrapCipherChain(cipherInstance)
    if nil == chainErr {
        return
    }

    refusal := exception.FromError(chainErr)
    for key, value := range refusalContext {
        refusal.SetContextValue(key, value)
    }

    exception.Panic(refusal)
}

/* answers the package cipher at the end of the chain, nil for a chain that ends without one, or the refusal of a malformed chain */
func unwrapCipherChain(cipherInstance Cipher) (valueSealer, error) {
    visited := make([]Cipher, 0, 2)
    current := cipherInstance

    for links := 0; ; links++ {
        if sealer, isSealer := current.(valueSealer); true == isSealer {
            return sealer, nil
        }

        unwrapper, isUnwrapper := current.(CipherUnwrapper)
        if false == isUnwrapper {
            return nil, nil
        }

        visited = append(visited, current)

        if maxCipherUnwrapDepth == links {
            return nil, exception.NewError(
                "encrypt cipher chain unwraps past the maximum depth",
                map[string]any{"maximum": maxCipherUnwrapDepth, "depth": len(visited), "chain": cipherTypesOf(visited)},
                nil,
            )
        }

        next := unwrapper.Unwrap()
        if true == exception.IsNil(next) {
            return nil, nil
        }

        if true == cipherVisited(visited, next) {
            return nil, exception.NewError(
                "encrypt cipher chain unwraps back to a cipher already in the chain",
                map[string]any{"depth": len(visited), "chain": cipherTypesOf(visited), "closingCipher": fmt.Sprintf("%T", next)},
                nil,
            )
        }

        current = next
    }
}

func cipherTypesOf(chain []Cipher) []string {
    types := make([]string, 0, len(chain))
    for _, link := range chain {
        types = append(types, fmt.Sprintf("%T", link))
    }

    return types
}

/* a cycle can only close through a pointer; a value decorator answering a copy of itself is stopped by the depth bound */
func cipherVisited(visited []Cipher, candidate Cipher) bool {
    candidateValue := reflect.ValueOf(candidate)
    if reflect.Pointer != candidateValue.Kind() {
        return false
    }

    for _, visitedCipher := range visited {
        visitedValue := reflect.ValueOf(visitedCipher)
        if reflect.Pointer == visitedValue.Kind() && visitedValue.Type() == candidateValue.Type() && visitedValue.Pointer() == candidateValue.Pointer() {
            return true
        }
    }

    return false
}
