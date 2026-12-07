package cache

import (
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* NewDeserializationError marks a cache read that found a payload the serializer cannot decode into the type the reader named, naming the keys it was found under. Remember treats this type as a miss and recomputes, overwriting the corrupt payload, while every other error means the cache failed; a Cache of your own that wraps its deserialization failures in it inherits that. */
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
