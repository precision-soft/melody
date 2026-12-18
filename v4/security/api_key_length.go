package security

import (
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

/* DefaultApiKeyMinimumLength is the fewest bytes an api key's expected value holds when MinimumKeyLength is left out: the whole header value, a scheme in front of the key included; unlike the HMAC and JWT floors, the field may lower it */
const DefaultApiKeyMinimumLength = 32

func refuseShortApiKey(expectedValue string, limit bound.Count, field string, door string) {
    resolved, resolveErr := bound.Resolve(
        limit,
        bound.Rule[int]{
            Name:    field,
            Default: DefaultApiKeyMinimumLength,
            Minimum: 1,
        },
    )
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    if resolved.Value > len(expectedValue) {
        shortKey := shortSecretContext("argument", "expectedValue", len(expectedValue), resolved.Value)
        shortKey["door"] = door
        shortKey["field"] = field

        exception.Panic(exception.NewError(
            "api key is shorter than its minimum: a short key is guessed by enumeration; use a longer random key, or lower "+field+" for a key another system imposes",
            shortKey,
            nil,
        ))
    }
}
