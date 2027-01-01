package httpclient

import (
    "net/textproto"
    "sort"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* canonicalizeHeaderMap normalizes every key to its canonical header spelling and refuses two spellings that collapse onto one, which would otherwise leave the value sent, often a credential, to map iteration order: nil and the refusal on a collision, the canonical map otherwise. The constructor and the request options both read it. */
func canonicalizeHeaderMap(headers map[string]string) (map[string]string, *exception.Error) {
    if nil == headers {
        return map[string]string{}, nil
    }

    canonical := make(map[string]string, len(headers))
    rawKeysByCanonicalKey := make(map[string]string, len(headers))

    for key, value := range headers {
        canonicalKey := canonicalHeaderKey(key)

        if true == transportWrittenHeaderNames[canonicalKey] {
            return nil, refuseTransportWrittenHeader(canonicalKey)
        }

        occupiedRawKey, occupied := rawKeysByCanonicalKey[canonicalKey]
        if true == occupied {
            conflictingKeys := []string{occupiedRawKey, key}
            sort.Strings(conflictingKeys)

            return nil, exception.NewError(
                "header keys collide after canonicalization",
                exceptioncontract.Context{
                    "header":         canonicalKey,
                    "firstHeaderKey": conflictingKeys[0],
                    "otherHeaderKey": conflictingKeys[1],
                },
                nil,
            )
        }

        rawKeysByCanonicalKey[canonicalKey] = key
        canonical[canonicalKey] = value
    }

    return canonical, nil
}

/* transportWrittenHeaderNames are the headers net/http writes from the request itself, dropping a value set in Header */
var transportWrittenHeaderNames = map[string]bool{
    "Host":              true,
    "Content-Length":    true,
    "Transfer-Encoding": true,
    "Trailer":           true,
}

func refuseTransportWrittenHeader(canonicalKey string) *exception.Error {
    return exception.NewError(
        "the header is written by the transport, which drops the value given",
        exceptioncontract.Context{
            "header": canonicalKey,
        },
        nil,
    )
}

func withHeaderNames(base map[string]bool, names []string) map[string]bool {
    union := make(map[string]bool, len(base)+len(names))
    for name := range base {
        union[name] = true
    }

    for _, name := range names {
        union[name] = true
    }

    return union
}

/* canonicalHeaderKey is the one reader of the spelling rule, so a key stored by the constructor and by a setter land on the same entry. */
func canonicalHeaderKey(key string) string {
    return textproto.CanonicalMIMEHeaderKey(key)
}
