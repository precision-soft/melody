package exception

import (
    "fmt"
    nethttp "net/http"
    "sync"
    "time"

    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

type HttpException struct {
    statusCode int
    message    string
    code       string
    key        string
    parameters map[string]any
    retryAfter time.Duration
    challenge  string
    /* stateMutex guards context and alreadyLogged: a memoized failure is shared across request goroutines. */
    stateMutex    sync.RWMutex
    context       exceptioncontract.Context
    causeErr      error
    alreadyLogged bool
}

/* Error answers a nil receiver with a placeholder, as Error.Error does. */
func (instance *HttpException) Error() string {
    if nil == instance {
        return "http exception carries no value"
    }

    if nil != instance.causeErr {
        return fmt.Sprintf("%s: %v", instance.message, instance.causeErr)
    }

    return instance.message
}

/* Unwrap answers nil on a nil receiver, as Error.Unwrap does. */
func (instance *HttpException) Unwrap() error {
    if nil == instance {
        return nil
    }

    return instance.causeErr
}

/* the accessors answer a nil receiver: Message the empty string, StatusCode zero; a zero-value HttpException, built without NewHttpError, answers StatusCode 500 */
func (instance *HttpException) Message() string {
    if nil == instance {
        return ""
    }

    return instance.message
}

func (instance *HttpException) Context() exceptioncontract.Context {
    if nil == instance {
        return nil
    }

    instance.stateMutex.RLock()
    defer instance.stateMutex.RUnlock()

    return copyStringMap(instance.context)
}

func (instance *HttpException) SetContext(context exceptioncontract.Context) {
    if nil == instance {
        return
    }

    instance.stateMutex.Lock()
    defer instance.stateMutex.Unlock()

    instance.context = copyStringMap(context)
}

func (instance *HttpException) SetContextValue(key string, value any) {
    if nil == instance {
        return
    }

    instance.stateMutex.Lock()
    defer instance.stateMutex.Unlock()

    /* the zero value carries a nil map */
    if nil == instance.context {
        instance.context = make(exceptioncontract.Context)
    }

    instance.context[key] = value
}

func (instance *HttpException) CauseErr() error {
    if nil == instance {
        return nil
    }

    return instance.causeErr
}

func (instance *HttpException) StatusCode() int {
    if nil == instance {
        return 0
    }

    /* a status outside the error range only reaches here through the zero value, which would otherwise be served as a 200 carrying the error body */
    if minimumHttpExceptionStatusCode > instance.statusCode || maximumHttpExceptionStatusCode < instance.statusCode {
        return nethttp.StatusInternalServerError
    }

    return instance.statusCode
}

/* Code answers the stable code a client branches on, which the error renderer serves inside the error object; an exception built without NewHttpError answers the empty string. */
func (instance *HttpException) Code() string {
    if nil == instance {
        return ""
    }

    return instance.code
}

/* Key answers the translation key the error renderer serves inside the error object, untranslated; an exception built without NewHttpError answers the empty string. */
func (instance *HttpException) Key() string {
    if nil == instance {
        return ""
    }

    return instance.key
}

/* RetryAfter answers how long the client should wait before it asks again, which the error renderer serves as the Retry-After header; an exception built without a delay, or a nil receiver, answers zero. */
func (instance *HttpException) RetryAfter() time.Duration {
    if nil == instance {
        return 0
    }

    return instance.retryAfter
}

/* Challenge answers the WWW-Authenticate value the error renderer serves for this 401; an exception built without one, or a nil receiver, answers "". */
func (instance *HttpException) Challenge() string {
    if nil == instance {
        return ""
    }

    return instance.challenge
}

/* Parameters answers a copy of the values the key is rendered with; an exception built without NewHttpError answers an empty map, a nil receiver nil. */
func (instance *HttpException) Parameters() map[string]any {
    if nil == instance {
        return nil
    }

    return copyStringMap(instance.parameters)
}

func (instance *HttpException) AlreadyLogged() bool {
    if nil == instance {
        return false
    }

    instance.stateMutex.RLock()
    defer instance.stateMutex.RUnlock()

    return true == instance.alreadyLogged
}

func (instance *HttpException) MarkAsLogged() {
    if nil == instance {
        return
    }

    instance.stateMutex.Lock()
    defer instance.stateMutex.Unlock()

    instance.alreadyLogged = true
}

var _ exceptioncontract.ContextProvider = (*HttpException)(nil)
var _ exceptioncontract.AlreadyLogged = (*HttpException)(nil)

/* IsHttpException answers whether AsHttpException would find a usable exception. */
func IsHttpException(err error) bool {
    return nil != AsHttpException(err)
}

func AsHttpException(err error) *HttpException {
    /* a typed nil at the top is refused like a plain nil; deeper in the chain the nil-receiver Unwrap ends the walk */
    if true == IsNil(err) {
        return nil
    }

    var httpExceptionInstance *HttpException
    if true == ChainAs(err, &httpExceptionInstance) && nil != httpExceptionInstance {
        return httpExceptionInstance
    }

    return nil
}

/* ContextKeyValidationErrors is the context key ValidationFailed files the validation errors under, the one the kernel's error response serves to the client */
const ContextKeyValidationErrors = "validationErrors"

func ValidationFailed(validationErrors any) *HttpException {
    httpException := NewHttpException(nethttp.StatusUnprocessableEntity, "validation failed")

    /* RenderExceptionResponse serves this key to the client */
    httpException.SetContextValue(ContextKeyValidationErrors, validationErrors)

    return httpException
}
