package container

import (
    "reflect"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
)

var (
    resolverInterfaceType = reflect.TypeOf((*containercontract.Resolver)(nil)).Elem()
    errorInterfaceType    = reflect.TypeOf((*error)(nil)).Elem()
)

/* reflectedProvider validates a hand-written provider and wraps it into the container's provider shape, re-checking the produced value against the declared type. It is the one place the provider contract is enforced, for every registration path. */
func reflectedProvider(serviceName string, provider any) (providerAny, reflect.Type, error) {
    /* a typed-nil provider function passes the callers' nil checks and would fail every resolution, so it is refused here */
    if true == internal.IsNilInterface(provider) {
        return nil, nil, exception.NewError(
            "the provider is required to register a service",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    providerValue := reflect.ValueOf(provider)
    providerType := providerValue.Type()

    validateRegistrarProviderSignatureErr := validateRegistrarProviderSignature(
        serviceName,
        providerType,
    )
    if nil != validateRegistrarProviderSignatureErr {
        return nil, nil, validateRegistrarProviderSignatureErr
    }

    serviceType := providerType.Out(0)

    wrappedProvider := func(resolver containercontract.Resolver) (any, error) {
        results := providerValue.Call(
            []reflect.Value{
                reflect.ValueOf(resolver),
            },
        )

        value := results[0].Interface()

        errorInterface := results[1].Interface()

        /* a typed-nil error from a concrete error type means no error */
        if true == internal.IsNilInterface(errorInterface) {
            errorInterface = nil
        }

        var err error
        if nil != errorInterface {
            var isError bool
            err, isError = errorInterface.(error)
            if false == isError {
                return nil, exception.NewError(
                    "provider for service returned a non error second value",
                    map[string]any{
                        "serviceName": serviceName,
                    },
                    nil,
                )
            }
        }

        /* the assignability re-check judges only a delivered value; with an error present the error is the failure */
        if nil == err && nil != value {
            valueType := reflect.TypeOf(value)
            if false == valueType.AssignableTo(serviceType) {
                return nil, exception.NewError(
                    "provider returned a value with unexpected type",
                    map[string]any{
                        "serviceName":  serviceName,
                        "expectedType": serviceType.String(),
                        "actualType":   valueType.String(),
                    },
                    nil,
                )
            }
        }

        return value, err
    }

    return wrappedProvider, serviceType, nil
}

func validateRegistrarProviderSignature(
    serviceName string,
    providerType reflect.Type,
) error {
    if reflect.Func != providerType.Kind() {
        return exception.NewError(
            "provider must be a function",
            map[string]any{
                "serviceName":  serviceName,
                "providerKind": providerType.Kind().String(),
            },
            nil,
        )
    }

    if 1 != providerType.NumIn() {
        return exception.NewError(
            "provider must accept exactly one argument",
            map[string]any{
                "serviceName": serviceName,
                "inputsCount": providerType.NumIn(),
            },
            nil,
        )
    }

    inputType := providerType.In(0)
    if resolverInterfaceType != inputType {
        return exception.NewError(
            "provider first argument must be exactly resolver",
            map[string]any{
                "serviceName":     serviceName,
                "expectedArgType": resolverInterfaceType.String(),
                "actualArgType":   inputType.String(),
            },
            nil,
        )
    }

    if 2 != providerType.NumOut() {
        return exception.NewError(
            "provider must return exactly two values",
            map[string]any{
                "serviceName":  serviceName,
                "outputsCount": providerType.NumOut(),
            },
            nil,
        )
    }

    valueType := providerType.Out(0)

    if true == isEmptyInterfaceType(valueType) {
        return exception.NewError(
            "provider must not return any",
            map[string]any{
                "serviceName": serviceName,
                "serviceType": valueType.String(),
            },
            nil,
        )
    }

    secondReturnType := providerType.Out(1)
    if false == secondReturnType.Implements(errorInterfaceType) {
        return exception.NewError(
            "provider second return value must be error",
            map[string]any{
                "serviceName":        serviceName,
                "expectedSecondType": errorInterfaceType.String(),
                "actualSecondType":   secondReturnType.String(),
            },
            nil,
        )
    }

    return nil
}

func isEmptyInterfaceType(targetType reflect.Type) bool {
    if reflect.Interface != targetType.Kind() {
        return false
    }

    if 0 != targetType.NumMethod() {
        return false
    }

    return true
}
