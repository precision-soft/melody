package logging

import (
    "context"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestLoggerFromRuntime_RefusesATypedNilLogger(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registerErr := serviceContainer.Register(
        ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return (*jsonLogger)(nil), nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    resolvedLogger := LoggerFromRuntime(runtimeInstance)

    if EmergencyLogger() != resolvedLogger {
        t.Fatalf("expected the typed-nil logger answered as the emergency logger, got %T", resolvedLogger)
    }
}

func TestLoggerFromResolverDoors_FindTheRegisteredLogger(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registeredLogger := NewNopLogger()

    registerErr := serviceContainer.Register(
        ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return registeredLogger, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    resolvedLogger, resolveErr := LoggerFromResolver(t.Context(), serviceContainer)
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if registeredLogger != resolvedLogger {
        t.Fatalf("expected the registered logger, got %T", resolvedLogger)
    }

    if registeredLogger != LoggerMustFromResolver(t.Context(), serviceContainer) {
        t.Fatalf("expected the must-door to return the same logger")
    }
}

func TestLoggerFromResolver_WithoutARegisteredLogger_ReportsTheFailure(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    resolvedLogger, resolveErr := LoggerFromResolver(t.Context(), serviceContainer)

    if nil == resolveErr {
        t.Fatalf("expected an error for a container with no logger, got %T", resolvedLogger)
    }

    if nil != resolvedLogger {
        t.Fatalf("expected no logger beside the error, got %T", resolvedLogger)
    }
}

func TestLoggerMustFromResolver_WithoutARegisteredLogger_Panics(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    defer func() {
        if nil == recover() {
            t.Fatalf("expected a panic for a container with no logger")
        }
    }()

    _ = LoggerMustFromResolver(t.Context(), serviceContainer)
}

func TestLoggerFromRuntime_ResolutionError_AnswersTheEmergencyLogger(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    resolvedLogger := LoggerFromRuntime(runtimeInstance)
    if EmergencyLogger() != resolvedLogger {
        t.Fatalf("expected the emergency logger when the logger cannot be resolved, got %T", resolvedLogger)
    }
}

func TestLoggerFromRuntime_FindsTheRegisteredLogger(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registeredLogger := NewNopLogger()

    registerErr := serviceContainer.Register(
        ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return registeredLogger, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    if registeredLogger != LoggerFromRuntime(runtimeInstance) {
        t.Fatalf("expected the registered logger from the soft runtime door")
    }

    if registeredLogger != LoggerMustFromRuntime(runtimeInstance) {
        t.Fatalf("expected the registered logger from the must runtime door")
    }

    resolvedLogger, resolveErr := LoggerFromResolver(runtimeInstance.Context(), serviceContainer)
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if registeredLogger != resolvedLogger {
        t.Fatalf("expected the registered logger from the container door")
    }

    if registeredLogger != LoggerMustFromResolver(runtimeInstance.Context(), serviceContainer) {
        t.Fatalf("expected the registered logger from the must container door")
    }
}
