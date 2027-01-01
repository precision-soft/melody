package debugcommand

import (
    "encoding/json"
    "errors"
    "fmt"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    middlewarepipeline "github.com/precision-soft/melody/v4/http/middleware/pipeline"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type middlewareCommandTestEnvelope struct {
    Data struct {
        Items []struct {
            Index int    `json:"index"`
            Name  string `json:"name"`
        } `json:"items"`
        Total  int         `json:"total"`
        Limit  bound.Count `json:"limit"`
        Offset bound.Count `json:"offset"`
    } `json:"data"`
}

func newMiddlewareTestCommand(middlewareCount int) *MiddlewareCommand {
    descriptions := make([]middlewarepipeline.MiddlewareDescription, 0, middlewareCount)
    middleware := make([]httpcontract.Middleware, 0, middlewareCount)

    for index := 0; index < middlewareCount; index++ {
        descriptions = append(
            descriptions,
            middlewarepipeline.MiddlewareDescription{
                Name:     fmt.Sprintf("middleware.%02d", index),
                Priority: 0,
            },
        )

        middleware = append(
            middleware,
            func(next httpcontract.Handler) httpcontract.Handler {
                return next
            },
        )
    }

    return NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return descriptions, nil, nil
        },
        func() ([]httpcontract.Middleware, error) {
            return middleware, nil
        },
    )
}

func newMiddlewareTestRuntime() *testRuntime {
    return newTestRuntime(container.NewContainer(container.ContainerConfig{}))
}

func decodeMiddlewareCommandEnvelope(t *testing.T, rendered string) middlewareCommandTestEnvelope {
    t.Helper()

    envelope := middlewareCommandTestEnvelope{}

    decodeErr := json.Unmarshal([]byte(rendered), &envelope)
    if nil != decodeErr {
        t.Fatalf("failed to decode the rendered envelope: %v, rendered %q", decodeErr, rendered)
    }

    return envelope
}

func TestMiddlewareCommand_AppliesLimitAndOffsetToTheRenderedItems(t *testing.T) {
    rendered, runErr := runDebugCommand(
        newMiddlewareTestCommand(10),
        newMiddlewareTestRuntime(),
        []string{"--format=json", "--limit=2", "--offset=4"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeMiddlewareCommandEnvelope(t, rendered)

    if 10 != envelope.Data.Total {
        t.Fatalf("expected total 10, got %d", envelope.Data.Total)
    }
    if 2 != len(envelope.Data.Items) {
        t.Fatalf("expected 2 items for --limit=2, got %d", len(envelope.Data.Items))
    }
    if 5 != envelope.Data.Items[0].Index {
        t.Fatalf("expected the window to start at --offset=4, got index %d", envelope.Data.Items[0].Index)
    }
    if 6 != envelope.Data.Items[1].Index {
        t.Fatalf("expected the second windowed item, got index %d", envelope.Data.Items[1].Index)
    }
}

func TestMiddlewareCommand_ReturnsNoItemsForAnOffsetPastTheTotal(t *testing.T) {
    rendered, runErr := runDebugCommand(
        newMiddlewareTestCommand(10),
        newMiddlewareTestRuntime(),
        []string{"--format=json", "--offset=25"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeMiddlewareCommandEnvelope(t, rendered)

    if 10 != envelope.Data.Total {
        t.Fatalf("expected total 10, got %d", envelope.Data.Total)
    }
    if 0 != len(envelope.Data.Items) {
        t.Fatalf("expected no items past the total, got %d", len(envelope.Data.Items))
    }
}

func TestMiddlewareCommand_ReturnsEveryItemWithoutALimit(t *testing.T) {
    rendered, runErr := runDebugCommand(
        newMiddlewareTestCommand(10),
        newMiddlewareTestRuntime(),
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeMiddlewareCommandEnvelope(t, rendered)

    if 10 != len(envelope.Data.Items) {
        t.Fatalf("expected 10 items without a limit, got %d", len(envelope.Data.Items))
    }
}

func TestMiddlewareCommand_WalksEveryItemExactlyOnceWhenPaging(t *testing.T) {
    command := newMiddlewareTestCommand(10)

    seen := map[int]int{}
    offset := 0

    for pageIndex := 0; pageIndex < 10; pageIndex++ {
        rendered, runErr := runDebugCommand(
            command,
            newMiddlewareTestRuntime(),
            []string{"--format=json", "--limit=3", fmt.Sprintf("--offset=%d", offset)},
        )
        if nil != runErr {
            t.Fatalf("expected no error, got %v", runErr)
        }

        envelope := decodeMiddlewareCommandEnvelope(t, rendered)

        if 0 == len(envelope.Data.Items) {
            break
        }

        for _, item := range envelope.Data.Items {
            seen[item.Index] = seen[item.Index] + 1
        }

        offset = offset + 3
    }

    if 10 != len(seen) {
        t.Fatalf("expected paging to walk 10 distinct middleware, got %d", len(seen))
    }

    for index, count := range seen {
        if 1 != count {
            t.Fatalf("middleware %d was returned %d times while paging", index, count)
        }
    }
}

func TestMiddlewareCommand_AppliesTheSameWindowInTheTableFormat(t *testing.T) {
    rendered, runErr := runDebugCommand(
        newMiddlewareTestCommand(10),
        newMiddlewareTestRuntime(),
        []string{"--format=table", "--table-width=400", "--limit=2", "--offset=4"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    row := debugTableBlockRow(rendered, "MIDDLEWARE")

    if 2 != len(row) {
        t.Fatalf("expected 2 table rows for --limit=2, got %d, rendered %q", len(row), rendered)
    }
    if "5" != row[0][0] {
        t.Fatalf("expected the table window to start at --offset=4, got index %q", row[0][0])
    }
    if "6" != row[1][0] {
        t.Fatalf("expected the second windowed table row, got index %q", row[1][0])
    }
}

func middlewareCommandIndexList(t *testing.T, arguments []string) []int {
    t.Helper()

    rendered, runErr := runDebugCommand(
        newMiddlewareTestCommand(10),
        newMiddlewareTestRuntime(),
        arguments,
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeMiddlewareCommandEnvelope(t, rendered)

    index := make([]int, 0, len(envelope.Data.Items))
    for _, item := range envelope.Data.Items {
        index = append(index, item.Index)
    }

    return index
}

func assertMiddlewareIndexList(t *testing.T, expected []int, actual []int) {
    t.Helper()

    if len(expected) != len(actual) {
        t.Fatalf("expected %v, got %v", expected, actual)
    }

    for position, value := range expected {
        if value != actual[position] {
            t.Fatalf("expected %v, got %v", expected, actual)
        }
    }
}

func TestMiddlewareCommand_KeepsTheAscendingOrderByDefault(t *testing.T) {
    assertMiddlewareIndexList(
        t,
        []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
        middlewareCommandIndexList(t, []string{"--format=json"}),
    )
}

func TestMiddlewareCommand_ReversesTheItemsForADescendingOrder(t *testing.T) {
    assertMiddlewareIndexList(
        t,
        []int{10, 9, 8, 7, 6, 5, 4, 3, 2, 1},
        middlewareCommandIndexList(t, []string{"--format=json", "--order=desc"}),
    )
}

func TestMiddlewareCommand_AppliesTheDescendingOrderBeforeTheWindow(t *testing.T) {
    assertMiddlewareIndexList(
        t,
        []int{10, 9, 8},
        middlewareCommandIndexList(t, []string{"--format=json", "--order=desc", "--limit=3"}),
    )

    assertMiddlewareIndexList(
        t,
        []int{7, 6},
        middlewareCommandIndexList(t, []string{"--format=json", "--order=desc", "--limit=2", "--offset=3"}),
    )
}

func TestMiddlewareCommand_WalksEveryItemExactlyOnceWhenPagingDescending(t *testing.T) {
    seen := map[int]int{}
    offset := 0

    for pageIndex := 0; pageIndex < 10; pageIndex++ {
        index := middlewareCommandIndexList(
            t,
            []string{"--format=json", "--order=desc", "--limit=4", fmt.Sprintf("--offset=%d", offset)},
        )

        if 0 == len(index) {
            break
        }

        for _, value := range index {
            seen[value] = seen[value] + 1
        }

        offset = offset + 4
    }

    if 10 != len(seen) {
        t.Fatalf("expected paging to walk 10 distinct middleware, got %d", len(seen))
    }

    for value, count := range seen {
        if 1 != count {
            t.Fatalf("middleware %d was returned %d times while paging descending", value, count)
        }
    }
}

func TestNewMiddlewareCommand_NilProvider_Panics(t *testing.T) {
    assertNilProviderPanics := func(expectedMessage string, construct func()) {
        defer func() {
            recoveredValue := recover()
            if nil == recoveredValue {
                t.Fatalf("expected a panic for a nil provider")
            }

            recoveredError, ok := recoveredValue.(*exception.Error)
            if false == ok || nil == recoveredError {
                t.Fatalf("expected the panic to carry an *exception.Error, got %v", recoveredValue)
            }

            if expectedMessage != recoveredError.Message() {
                t.Fatalf("unexpected message %q", recoveredError.Message())
            }
        }()

        construct()
    }

    assertNilProviderPanics("middleware command created with nil description provider", func() {
        NewMiddlewareCommand(nil, func() ([]httpcontract.Middleware, error) { return nil, nil })
    })

    assertNilProviderPanics("middleware command created with nil build provider", func() {
        NewMiddlewareCommand(
            func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
                return nil, nil, nil
            },
            nil,
        )
    })
}

func TestMiddlewareCommand_ZeroValueProvider_ReturnsANamedError(t *testing.T) {
    _, runErr := runDebugCommand(
        &MiddlewareCommand{},
        newTestRuntime(container.NewContainer(container.ContainerConfig{})),
        []string{"--format=json"},
    )

    if nil == runErr {
        t.Fatalf("expected an error for a nil provider")
    }

    if false == strings.Contains(runErr.Error(), "middleware provider is nil") {
        t.Fatalf("expected the named refusal, got %v", runErr)
    }
}

func TestMiddlewareCommand_ZeroValueProviderRendersTheEnvelopeBeforeItFails(t *testing.T) {
    rendered, runErr := runDebugCommand(
        &MiddlewareCommand{},
        newTestRuntime(container.NewContainer(container.ContainerConfig{})),
        []string{"--format=json"},
    )

    decoded := struct {
        Error struct {
            Code    string `json:"code"`
            Message string `json:"message"`
        } `json:"error"`
    }{}
    if decodeErr := json.Unmarshal([]byte(rendered), &decoded); nil != decodeErr {
        t.Fatalf("expected a json document on the stream, got %q (%v)", rendered, decodeErr)
    }
    if "debug.providerNil" != decoded.Error.Code || "middleware provider is nil" != decoded.Error.Message {
        t.Fatalf("expected the named refusal on the envelope, got %+v", decoded.Error)
    }

    var exitError *exception.ExitError
    if false == errors.As(runErr, &exitError) || 1 != exitError.ExitCode() {
        t.Fatalf("expected the envelope's exit-coded error, got %v", runErr)
    }
}

func TestMiddlewareCommand_DefaultListingRunsNoBuild(t *testing.T) {
    buildRuns := 0

    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return []middlewarepipeline.MiddlewareDescription{
                {Name: "static", Priority: 1000, FunctionName: "example/static.Middleware"},
            }, nil, nil
        },
        func() ([]httpcontract.Middleware, error) {
            buildRuns = buildRuns + 1

            return nil, nil
        },
    )

    rendered, runErr := runDebugCommand(command, newMiddlewareTestRuntime(), []string{"--format=table", "--table-width=400"})
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if 0 != buildRuns {
        t.Fatalf("expected the default listing to run no build, ran %d times", buildRuns)
    }

    row := debugTableBlockRow(rendered, "MIDDLEWARE")
    if 1 != len(row) {
        t.Fatalf("expected one row, got %d in %q", len(row), rendered)
    }

    if "static" != row[0][1] || "1000" != row[0][2] || "example/static.Middleware" != row[0][3] || "active" != row[0][4] {
        t.Fatalf("expected the description columns, got %v", row[0])
    }

    _, buildRunErr := runDebugCommand(command, newMiddlewareTestRuntime(), []string{"--format=json", "--build"})
    if nil != buildRunErr {
        t.Fatalf("expected no error, got %v", buildRunErr)
    }

    if 1 != buildRuns {
        t.Fatalf("expected --build to run the build once, ran %d times", buildRuns)
    }
}

func TestMiddlewareCommand_ListsTheInactiveEntriesWithTheirReason(t *testing.T) {
    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            _, report, describeErr := middlewarepipeline.NewBuilder(
                []middlewarepipeline.HttpMiddlewareDefinition{
                    {Name: "profiler", EnabledEnvironments: []string{"dev"}, Factory: newInactiveTestMiddlewareFactory()},
                },
            ).Describe("prod", "")
            if nil != describeErr {
                t.Fatalf("expected the description to build, got %v", describeErr)
            }

            return []middlewarepipeline.MiddlewareDescription{{Name: "static", Priority: 1000}}, report, nil
        },
        func() ([]httpcontract.Middleware, error) {
            return nil, nil
        },
    )

    rendered, runErr := runDebugCommand(command, newMiddlewareTestRuntime(), []string{"--format=table", "--table-width=400"})
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    row := debugTableBlockRow(rendered, "MIDDLEWARE")
    if 2 != len(row) {
        t.Fatalf("expected an active and an inactive row, got %d in %q", len(row), rendered)
    }

    if "profiler" != row[1][1] || "inactive" != row[1][4] || "disabled: environment mismatch" != row[1][5] {
        t.Fatalf("expected the inactive row with its reason, got %v", row[1])
    }
}

func TestMiddlewareCommand_BuildRecoversAPanickingFactory(t *testing.T) {
    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return nil, nil, nil
        },
        func() ([]httpcontract.Middleware, error) {
            panic("factory exploded")
        },
    )

    rendered, runErr := runDebugCommand(command, newMiddlewareTestRuntime(), []string{"--format=json", "--build"})

    if nil == runErr {
        t.Fatalf("expected the rendered failure to carry an error, got nil")
    }

    if false == strings.Contains(rendered, "middleware build panicked") || false == strings.Contains(rendered, "factory exploded") {
        t.Fatalf("expected the recovered panic in the envelope, got %q", rendered)
    }
}

func TestMiddlewareCommand_RendersTheDescriptionRefusal(t *testing.T) {
    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return nil, nil, exception.NewError("middleware pipeline has a cycle", nil, nil)
        },
        func() ([]httpcontract.Middleware, error) {
            return nil, nil
        },
    )

    rendered, runErr := runDebugCommand(command, newMiddlewareTestRuntime(), []string{"--format=json"})

    if nil == runErr {
        t.Fatalf("expected the refusal to carry an error, got nil")
    }

    if false == strings.Contains(rendered, "debug.describeFailed") || false == strings.Contains(rendered, "middleware pipeline has a cycle") {
        t.Fatalf("expected the refusal in the envelope, got %q", rendered)
    }
}

func TestMiddlewareCommand_SameNameInactiveEntriesKeepTheReasonOrder(t *testing.T) {
    definitions := []middlewarepipeline.HttpMiddlewareDefinition{
        {Name: "profiler", Factory: newInactiveTestMiddlewareFactory()},
    }
    for index := 0; index < 5; index++ {
        definitions = append(definitions, middlewarepipeline.HttpMiddlewareDefinition{Name: "profiler", Factory: newInactiveTestMiddlewareFactory()})
    }
    for index := 0; index < 5; index++ {
        definitions = append(definitions, middlewarepipeline.HttpMiddlewareDefinition{Name: "profiler", Groups: []string{"admin"}, Factory: newInactiveTestMiddlewareFactory()})
    }
    for index := 0; index < 5; index++ {
        definitions = append(definitions, middlewarepipeline.HttpMiddlewareDefinition{Name: "profiler", EnabledEnvironments: []string{"dev"}, Factory: newInactiveTestMiddlewareFactory()})
    }

    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            _, report, describeErr := middlewarepipeline.NewBuilder(definitions).Describe("prod", "http")
            if nil != describeErr {
                t.Fatalf("expected the description to build, got %v", describeErr)
            }

            return nil, report, nil
        },
        func() ([]httpcontract.Middleware, error) {
            return nil, nil
        },
    )

    rendered, runErr := runDebugCommand(command, newMiddlewareTestRuntime(), []string{"--format=table", "--table-width=400"})
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    row := debugTableBlockRow(rendered, "MIDDLEWARE")
    if 15 != len(row) {
        t.Fatalf("expected 15 inactive rows, got %d", len(row))
    }

    expectedReasons := []string{"disabled: environment mismatch", "disabled: group mismatch", "skipped: duplicate definition"}
    for index, columns := range row {
        expectedReason := expectedReasons[index/5]
        if expectedReason != columns[5] {
            t.Fatalf("expected the same-name rows ordered by reason, row %d carries %q", index, columns[5])
        }
    }
}

func TestMiddlewareCommand_TheReasonKeyIsPresentOnEveryRow(t *testing.T) {
    rendered, runErr := runDebugCommand(
        NewMiddlewareCommand(
            func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
                return []middlewarepipeline.MiddlewareDescription{
                    {Name: "cors", Priority: 100, FunctionName: "cors.Middleware"},
                }, nil, nil
            },
            func() ([]httpcontract.Middleware, error) {
                return nil, nil
            },
        ),
        newTestRuntime(container.NewContainer(container.ContainerConfig{})),
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    decoded := struct {
        Data struct {
            Items []map[string]any `json:"items"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(rendered), &decoded); nil != decodeErr {
        t.Fatalf("failed to decode the rendered envelope: %v, rendered %q", decodeErr, rendered)
    }

    if 1 != len(decoded.Data.Items) {
        t.Fatalf("expected the one middleware, got %d in %q", len(decoded.Data.Items), rendered)
    }

    reasonValue, hasReason := decoded.Data.Items[0]["reason"]
    if false == hasReason {
        t.Fatalf("expected the reason key on an active row, got %q", rendered)
    }

    if "" != reasonValue {
        t.Fatalf("expected an empty reason on an active row, got %#v", reasonValue)
    }
}

var errMiddlewareFactoryPanicked = errors.New("the middleware factory panicked")

func newPanickingBuildMiddlewareCommand(recoveredValue any) *MiddlewareCommand {
    return NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return nil, nil, nil
        },
        func() ([]httpcontract.Middleware, error) {
            panic(recoveredValue)
        },
    )
}

func TestMiddlewareCommand_ABuildPanicKeepsAnErrorPanicValueAsItsCause(t *testing.T) {
    _, buildErr := newPanickingBuildMiddlewareCommand(errMiddlewareFactoryPanicked).runBuildProviderRecovered()

    if false == errors.Is(buildErr, errMiddlewareFactoryPanicked) || false == strings.Contains(buildErr.Error(), "middleware build panicked") {
        t.Fatalf("expected the panic value as the cause of the build failure, got %v", buildErr)
    }
}

func TestMiddlewareCommand_ABuildPanicCarryingAnExitErrorIsReRaised(t *testing.T) {
    exitErr := exception.NewExitError(3, exception.NewError("the factory ended the command", nil, nil))

    defer func() {
        recovered := recover()
        if exitErr != recovered {
            t.Fatalf("expected the exit error re-raised whole, got %v", recovered)
        }
    }()

    _, _ = newPanickingBuildMiddlewareCommand(exitErr).runBuildProviderRecovered()

    t.Fatalf("expected the exit error re-raised")
}

func newInactiveTestMiddlewareFactory() middlewarepipeline.MiddlewareFactory {
    return func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error) {
        return nil, nil
    }
}

func TestMiddlewareCommand_AFactoryPanickingUnderTheFinishedBootRuntimeNamesTheFinishedBoot(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[string](serviceContainer, "app.middleware.boot.value", func(resolver containercontract.Resolver) (string, error) {
        return "value", nil
    }, containercontract.RegisterOptions{})

    bootRuntime, finishBoot := runtime.NewBoot(t.Context(), serviceContainer)
    if finishErr := finishBoot(); nil != finishErr {
        t.Fatalf("finish the boot: %v", finishErr)
    }

    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return nil, nil, nil
        },
        func() ([]httpcontract.Middleware, error) {
            _ = runtime.MustFromRuntime[string](bootRuntime, "app.middleware.boot.value")

            return nil, nil
        },
    )

    _, buildErr := command.runBuildProviderRecovered()
    if false == errors.Is(buildErr, containercontract.ErrBootFinished) || false == errors.Is(buildErr, container.ErrScopeClosed) {
        t.Fatalf("expected the recovered build error to name ErrBootFinished and ErrScopeClosed, got %v", buildErr)
    }

    if false == strings.Contains(strings.Join(resolveErrorCauseChain(buildErr), "\n"), "the application boot has finished") {
        t.Fatalf("expected the cause chain to name the finished boot, got %v", resolveErrorCauseChain(buildErr))
    }
}

func TestMiddlewareCommand_TheBuildAndDescriptionFailuresRedactAUrlPassword(t *testing.T) {
    failure := exception.NewError(
        "middleware cannot reach postgres://app:hunter2@db:5432/app",
        nil,
        exception.NewError("dial postgres://app:hunter3@db/app refused", nil, nil),
    )

    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return nil, nil, failure
        },
        func() ([]httpcontract.Middleware, error) {
            return nil, failure
        },
    )

    for _, arguments := range [][]string{{"--format=json", "--build"}, {"--format=json"}, {"--build"}} {
        rendered, runErr := runDebugCommand(command, newMiddlewareTestRuntime(), arguments)
        if nil == runErr {
            t.Fatalf("expected the failure to carry an error under %v, got nil", arguments)
        }

        if true == strings.Contains(rendered, "hunter2") || true == strings.Contains(rendered, "hunter3") {
            t.Fatalf("expected the passwords redacted under %v, got %q", arguments, rendered)
        }

        if false == strings.Contains(rendered, "db:5432/app") {
            t.Fatalf("expected the failure still named under %v, got %q", arguments, rendered)
        }
    }
}

func TestMiddlewareCommand_ABuildFailureWithoutACauseRendersAnEmptyCauseChain(t *testing.T) {
    command := NewMiddlewareCommand(
        func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
            return nil, nil, nil
        },
        func() ([]httpcontract.Middleware, error) {
            return nil, exception.NewError("the factory refused", nil, nil)
        },
    )

    rendered, runErr := runDebugCommand(command, newMiddlewareTestRuntime(), []string{"--format=json", "--build"})
    if nil == runErr {
        t.Fatalf("expected the failure to carry an error, got nil")
    }

    if true == strings.Contains(rendered, `"causeChain":null`) || false == strings.Contains(rendered, `"causeChain":[]`) {
        t.Fatalf("expected the cause chain an empty array, as debug:container renders it, got %q", rendered)
    }
}
