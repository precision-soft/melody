package validation

import (
    "context"
    goerrors "errors"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

func pointerOf(value string) *string {
    return &value
}

func recoveredPanicContext(callback func()) (context exceptioncontract.Context) {
    defer func() {
        if exceptionErr, isExceptionError := recover().(*exception.Error); true == isExceptionError && nil != exceptionErr {
            context = exceptionErr.Context()
        }
    }()

    callback()

    return nil
}

func testValidationRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
}

func verifiedTypeFaults(t *testing.T, err error) []map[string]any {
    t.Helper()

    if nil == err {
        t.Fatalf("expected the type to be refused")
    }

    if false == goerrors.Is(err, ErrTypeDeclarationRefused) {
        t.Fatalf("expected the refusal to wrap ErrTypeDeclarationRefused, got %v", err)
    }

    var exceptionErr *exception.Error
    if false == goerrors.As(err, &exceptionErr) {
        t.Fatalf("expected an *exception.Error, got %T", err)
    }

    faults, isList := exceptionErr.Context()["faults"].([]map[string]any)
    if false == isList {
        t.Fatalf("expected the faults list in the context, got %#v", exceptionErr.Context())
    }

    return faults
}

func assertCharacterConstraintExits(t *testing.T, constraint interface {
    Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError
}, validValue string, expectedRefusalCode string) {
    t.Helper()

    if validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, nil); nil != validationError {
        t.Fatalf("expected an absent value to pass, got %v", validationError)
    }

    var absentPointer *string
    if validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, absentPointer); nil != validationError {
        t.Fatalf("expected a nil pointer to pass, got %v", validationError)
    }

    if validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, ""); nil != validationError {
        t.Fatalf("expected an empty string to pass, got %v", validationError)
    }

    if validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, pointerOf("")); nil != validationError {
        t.Fatalf("expected a pointer to an empty string to pass, got %v", validationError)
    }

    if validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, validValue); nil != validationError {
        t.Fatalf("expected %q to pass, got %v", validValue, validationError)
    }

    for _, refusedValue := range []any{42, []byte("letters"), true, 1.5, []string{"letters"}} {
        validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, refusedValue)
        if nil == validationError {
            t.Fatalf("expected %#v to be refused rather than silently passed", refusedValue)
        }

        if "value must be a string" != validationError.Message() {
            t.Fatalf("expected the type refusal message for %#v, got %q", refusedValue, validationError.Message())
        }

        if expectedRefusalCode != validationError.Code() {
            t.Fatalf("expected the refusal to carry the constraint's own code, got %q", validationError.Code())
        }
    }
}

type namedString string
