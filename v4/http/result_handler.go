package http

import (
    "errors"
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    "github.com/precision-soft/melody/v4/serializer"
)

type ResultHandler func(
    runtimeInstance containercontract.Runtime,
    writer nethttp.ResponseWriter,
    request httpcontract.Request,
) (any, error)

func WrapResultHandler(resultHandler ResultHandler) httpcontract.Handler {
    return func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        value, err := resultHandler(runtimeInstance, writer, request)
        if nil != err {
            return nil, err
        }

        return NormalizeResultToResponse(runtimeInstance, request, value)
    }
}

func NormalizeResultToResponse(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    value any,
) (httpcontract.Response, error) {
    response, negotiated, err := normalizeResultToResponse(runtimeInstance, request, value)
    if true == negotiated && nil == err {
        AddVary(response, HeaderAccept)
    }

    return response, err
}

/* the second answer reports a body chosen on Accept: the serializer manager's, its 406 or the default it fell back to */
func normalizeResultToResponse(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    value any,
) (httpcontract.Response, bool, error) {
    if nil == value {
        return nil, false, nil
    }

    /* a value implementing the Response contract is served with its own status and headers, not serialized; a typed nil is read through the interface */
    responseInstance, ok := value.(httpcontract.Response)
    if true == ok {
        if true == exception.IsNil(responseInstance) {
            return nil, false, nil
        }

        return responseInstance, false, nil
    }

    stringValue, ok := value.(string)
    if true == ok {
        return TextResponse(nethttp.StatusOK, stringValue), false, nil
    }

    bytesValue, ok := value.([]byte)
    if true == ok {
        response := NewResponse(nethttp.StatusOK, bytesValue)
        response.headers.Set("Content-Type", ContentTypeOctetStream)

        return response, false, nil
    }

    negotiated := false

    if nil != runtimeInstance {
        serializerManager, serializerManagerErr := serializer.SerializerManagerFromRuntime(runtimeInstance)
        logUnresolvedSerializer(runtimeInstance, "failed to resolve the serializer manager", serializerManagerErr)

        if nil == serializerManagerErr && nil != serializerManager {
            negotiated = true

            /* every Accept line is joined before parsing, since the header is list-typed */
            acceptHeader := joinedAcceptHeader(request)

            serializerInstance, err := serializerManager.ResolveByAcceptHeader(acceptHeader)

            /* a header refusing every available media type is answered not acceptable; one that matches nothing falls through to the default representation */
            if true == errors.Is(err, serializer.ErrNotAcceptable) {
                return EmptyResponse(nethttp.StatusNotAcceptable), true, nil
            }

            /* any other resolution failure is recorded before the fallback serves the default representation */
            if nil != err {
                loggerInstance := logging.LoggerFromRuntime(runtimeInstance)
                if nil != loggerInstance {
                    loggerInstance.Warning(
                        "serializer resolution failed, serving the default representation",
                        exception.LogContext(
                            err,
                            exception.LogContextOptions{
                                Extra: exceptioncontract.Context{
                                    "acceptHeader": internal.BoundDiagnosticText(acceptHeader),
                                },
                            },
                        ),
                    )
                }
            }

            if nil == err && nil != serializerInstance {
                serializedBytes, err := serializerInstance.Serialize(value)
                if nil != err {
                    return nil, negotiated, exception.NewError("failed to serialize controller result", map[string]any{}, err)
                }

                response := NewResponse(nethttp.StatusOK, serializedBytes)
                response.headers.Set("Content-Type", serializerInstance.ContentType())

                return response, true, nil
            }
        }

        serializerInstance, serializerErr := serializer.SerializerFromRuntime(runtimeInstance)
        logUnresolvedSerializer(runtimeInstance, "failed to resolve the serializer", serializerErr)

        if nil == serializerErr && false == exception.IsNil(serializerInstance) {
            serializedBytes, err := serializerInstance.Serialize(value)
            if nil != err {
                return nil, negotiated, exception.NewError("failed to serialize controller result", map[string]any{}, err)
            }

            response := NewResponse(nethttp.StatusOK, serializedBytes)
            response.headers.Set("Content-Type", serializerInstance.ContentType())

            return response, negotiated, nil
        }
    }

    response, jsonResponseErr := JsonResponse(nethttp.StatusOK, value)
    if nil != jsonResponseErr {
        return nil, negotiated, exception.NewError("failed to normalize controller result", map[string]any{}, jsonResponseErr)
    }

    return response, negotiated, nil
}

/* an unresolved serializer falls through to the default representation, so its failure is only journaled */
func logUnresolvedSerializer(runtimeInstance containercontract.Runtime, message string, resolveErr error) {
    if nil == resolveErr {
        return
    }

    if logger := logging.LoggerFromRuntime(runtimeInstance); false == exception.IsNil(logger) {
        logger.Error(message, exception.LogContext(resolveErr, exception.LogContextOptions{}))
    }
}
