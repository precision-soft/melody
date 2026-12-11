package cache

import (
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* NewDeserializationError marks a cache read whose payload does not decode, naming its keys. */
func NewDeserializationError(keys []string, causeErr error) *DeserializationError {
    /* a Many may find many corrupt keys, so at most deserializationErrorKeysLimit are named */
    namedKeys := make([]string, 0, min(len(keys), deserializationErrorKeysLimit))
    for _, key := range keys {
        if deserializationErrorKeysLimit <= len(namedKeys) {
            break
        }

        namedKeys = append(namedKeys, renderedCacheKey(key))
    }

    errorContext := exceptioncontract.Context{
        "keys": namedKeys,
    }

    if deserializationErrorKeysLimit < len(keys) {
        errorContext["keyCount"] = len(keys)
    }

    return &DeserializationError{
        exceptionErr: exception.NewError(
            "cache payload deserialization failed",
            errorContext,
            causeErr,
        ),
    }
}

/* deserializationErrorKeysLimit is how many corrupt keys one DeserializationError names */
const deserializationErrorKeysLimit = 32

type DeserializationError struct {
    exceptionErr *exception.Error
}

func (instance *DeserializationError) Error() string {
    return instance.exceptionErr.Error()
}

func (instance *DeserializationError) Unwrap() error {
    return instance.exceptionErr
}

func IsDeserializationError(err error) bool {
    var deserializationErr *DeserializationError

    return exception.ChainAs(err, &deserializationErr)
}
