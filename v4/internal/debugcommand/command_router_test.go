package debugcommand

import (
    "encoding/json"
    "fmt"
    nethttp "net/http"
    "net/url"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type routerCommandTestEnvelope struct {
    Data struct {
        Items []struct {
            Pattern string `json:"pattern"`
            Order   int    `json:"order"`
        } `json:"items"`
        Total  int         `json:"total"`
        Limit  bound.Count `json:"limit"`
        Offset bound.Count `json:"offset"`
    } `json:"data"`
}

func decodeRouterCommandEnvelope(t *testing.T, rendered string) routerCommandTestEnvelope {
    t.Helper()

    envelope := routerCommandTestEnvelope{}

    decodeErr := json.Unmarshal([]byte(rendered), &envelope)
    if nil != decodeErr {
        t.Fatalf("failed to decode the rendered envelope: %v, rendered %q", decodeErr, rendered)
    }

    return envelope
}

func TestRouterCommand_AppliesLimitAndOffsetToTheRenderedItems(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=json", "--limit=2", "--offset=4"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeRouterCommandEnvelope(t, rendered)

    if 10 != envelope.Data.Total {
        t.Fatalf("expected total 10, got %d", envelope.Data.Total)
    }
    if 2 != len(envelope.Data.Items) {
        t.Fatalf("expected 2 items for --limit=2, got %d", len(envelope.Data.Items))
    }
    if bound.Of(2) != envelope.Data.Limit || bound.Of(4) != envelope.Data.Offset {
        t.Fatalf("expected the payload to carry --limit=2 and --offset=4, got %v and %v", envelope.Data.Limit, envelope.Data.Offset)
    }
    if "/route/04" != envelope.Data.Items[0].Pattern {
        t.Fatalf("expected the window to start at --offset=4, got %q", envelope.Data.Items[0].Pattern)
    }
    if "/route/05" != envelope.Data.Items[1].Pattern {
        t.Fatalf("expected the second windowed item, got %q", envelope.Data.Items[1].Pattern)
    }
}

func TestRouterCommand_ReturnsNoItemsForAnOffsetPastTheTotal(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=json", "--offset=25"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeRouterCommandEnvelope(t, rendered)

    if 10 != envelope.Data.Total {
        t.Fatalf("expected total 10, got %d", envelope.Data.Total)
    }
    if 0 != len(envelope.Data.Items) {
        t.Fatalf("expected no items past the total, got %d", len(envelope.Data.Items))
    }
}

func TestRouterCommand_ReturnsEveryItemWithoutALimit(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeRouterCommandEnvelope(t, rendered)

    if 10 != len(envelope.Data.Items) {
        t.Fatalf("expected 10 items without a limit, got %d", len(envelope.Data.Items))
    }
    if false == envelope.Data.Limit.IsAbsent() || false == envelope.Data.Offset.IsAbsent() {
        t.Fatalf("expected the payload to carry the limit and the offset as left out, got %v and %v", envelope.Data.Limit, envelope.Data.Offset)
    }
}

func TestRouterCommand_WalksEveryItemExactlyOnceWhenPaging(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    seen := map[string]int{}
    offset := 0

    for pageIndex := 0; pageIndex < 10; pageIndex++ {
        rendered, runErr := runDebugCommand(
            &RouterCommand{},
            runtimeInstance,
            []string{"--format=json", "--limit=3", fmt.Sprintf("--offset=%d", offset)},
        )
        if nil != runErr {
            t.Fatalf("expected no error, got %v", runErr)
        }

        envelope := decodeRouterCommandEnvelope(t, rendered)

        if 0 == len(envelope.Data.Items) {
            break
        }

        for _, item := range envelope.Data.Items {
            seen[item.Pattern] = seen[item.Pattern] + 1
        }

        offset = offset + 3
    }

    if 10 != len(seen) {
        t.Fatalf("expected paging to walk 10 distinct routes, got %d", len(seen))
    }

    for pattern, count := range seen {
        if 1 != count {
            t.Fatalf("route %q was returned %d times while paging", pattern, count)
        }
    }
}

func routerCommandPatternList(envelope routerCommandTestEnvelope) []string {
    patterns := make([]string, 0, len(envelope.Data.Items))
    for _, item := range envelope.Data.Items {
        patterns = append(patterns, item.Pattern)
    }

    return patterns
}

func TestRouterCommand_ReversesTheItemsForADescendingOrder(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    ascendingRendered, ascendingErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=json", "--order=asc"},
    )
    if nil != ascendingErr {
        t.Fatalf("expected no error, got %v", ascendingErr)
    }

    descendingRendered, descendingErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=json", "--order=desc"},
    )
    if nil != descendingErr {
        t.Fatalf("expected no error, got %v", descendingErr)
    }

    ascending := routerCommandPatternList(decodeRouterCommandEnvelope(t, ascendingRendered))
    descending := routerCommandPatternList(decodeRouterCommandEnvelope(t, descendingRendered))

    if len(ascending) != len(descending) {
        t.Fatalf("expected %d items, got %d", len(ascending), len(descending))
    }

    for index, pattern := range ascending {
        expected := descending[len(descending)-1-index]
        if expected != pattern {
            t.Fatalf("expected the descending order to be the reverse of %v, got %v", ascending, descending)
        }
    }
}

func TestRouterCommand_AppliesTheDescendingOrderBeforeTheWindow(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=json", "--order=desc", "--limit=3"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    patterns := routerCommandPatternList(decodeRouterCommandEnvelope(t, rendered))

    expected := []string{"/route/09", "/route/08", "/route/07"}

    if len(expected) != len(patterns) {
        t.Fatalf("expected %v, got %v", expected, patterns)
    }

    for index, pattern := range expected {
        if pattern != patterns[index] {
            t.Fatalf("expected %v, got %v", expected, patterns)
        }
    }
}

func TestRouterCommand_WalksEveryItemExactlyOnceWhenPagingDescending(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    seen := map[string]int{}
    offset := 0

    for pageIndex := 0; pageIndex < 10; pageIndex++ {
        rendered, runErr := runDebugCommand(
            &RouterCommand{},
            runtimeInstance,
            []string{"--format=json", "--order=desc", "--limit=3", fmt.Sprintf("--offset=%d", offset)},
        )
        if nil != runErr {
            t.Fatalf("expected no error, got %v", runErr)
        }

        envelope := decodeRouterCommandEnvelope(t, rendered)

        if 0 == len(envelope.Data.Items) {
            break
        }

        for _, item := range envelope.Data.Items {
            seen[item.Pattern] = seen[item.Pattern] + 1
        }

        offset = offset + 3
    }

    if 10 != len(seen) {
        t.Fatalf("expected paging to walk 10 distinct routes, got %d", len(seen))
    }

    for pattern, count := range seen {
        if 1 != count {
            t.Fatalf("route %q was returned %d times while paging descending", pattern, count)
        }
    }
}

func TestRouterCommand_AppliesTheSameWindowInTheTableFormat(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=table", "--table-width=400", "--limit=2", "--offset=4"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    row := debugTableBlockRow(rendered, "ROUTES")

    if 2 != len(row) {
        t.Fatalf("expected 2 table rows for --limit=2, got %d, rendered %q", len(row), rendered)
    }
    if "/route/04" != row[0][1] {
        t.Fatalf("expected the table window to start at --offset=4, got %q", row[0][1])
    }
    if "/route/05" != row[1][1] {
        t.Fatalf("expected the second windowed table row, got %q", row[1][1])
    }

    if false == strings.Contains(rendered, "ROUTES: 10 total | 2 shown") {
        t.Fatalf("expected the summary to report the shown count, got %q", rendered)
    }
}

func TestRouterCommand_ReportsTheShownCountInTheTableSummaryWhenWindowed(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=table", "--limit=3"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if false == strings.Contains(rendered, "ROUTES: 10 total | 3 shown") {
        t.Fatalf("expected the summary to report the shown count, got %q", rendered)
    }
}

func TestRouterCommand_OmitsTheShownCountWhenNothingIsWindowedAway(t *testing.T) {
    runtimeInstance := newRouterTestRuntime(10)

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        runtimeInstance,
        []string{"--format=table"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if true == strings.Contains(rendered, "shown") {
        t.Fatalf("expected no shown count for an unwindowed list, got %q", rendered)
    }
}

func TestRouterCommand_RendersThePriorityAndTheRegistrationOrder(t *testing.T) {
    router := http.NewRouter()

    handler := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return nil, nil
    }

    router.Handle(
        "/overlap",
        handler,
        http.RouteOptions{Methods: []string{nethttp.MethodGet}},
    )
    router.Handle(
        "/overlap",
        handler,
        http.RouteOptions{Methods: []string{nethttp.MethodGet}, Priority: 10},
    )

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) {
            return router, nil
        },
        container.RegisterOptions{},
    )

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        newTestRuntime(serviceContainer),
        []string{"--format=table", "--table-width=400"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    row := debugTableBlockRow(rendered, "ROUTES")
    if 2 != len(row) {
        t.Fatalf("expected two rows, got %d in %q", len(row), rendered)
    }

    if fmt.Sprintf("%v", row[0]) == fmt.Sprintf("%v", row[1]) {
        t.Fatalf("expected the overlapping routes to render distinguishably, got %v twice", row[0])
    }

    if "0" != row[0][3] || "10" != row[1][3] {
        t.Fatalf("expected the priority column, got %q and %q", row[0][3], row[1][3])
    }

    if "1" != row[0][4] || "2" != row[1][4] {
        t.Fatalf("expected the registration order column, got %q and %q", row[0][4], row[1][4])
    }
}

func TestRouterCommand_CarriesTheDiscriminatorsInJsonAndVerboseTable(t *testing.T) {
    router := http.NewRouter()

    handler := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return nil, nil
    }

    router.Handle(
        "/detail/:id",
        handler,
        http.RouteOptions{
            Name:         "detail.route",
            Methods:      []string{nethttp.MethodGet},
            Requirements: map[string]string{"id": "[0-9]+"},
            Defaults:     map[string]string{"id": "1"},
            Priority:     5,
            Attributes:   map[string]any{"section": "catalog"},
        },
    )

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) {
            return router, nil
        },
        container.RegisterOptions{},
    )

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        newTestRuntime(serviceContainer),
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := struct {
        Data struct {
            Items []struct {
                Priority     int               `json:"priority"`
                Order        int               `json:"order"`
                Requirements map[string]string `json:"requirements"`
                Defaults     map[string]string `json:"defaults"`
                Attributes   map[string]any    `json:"attributes"`
            } `json:"items"`
        } `json:"data"`
    }{}

    if decodeErr := json.Unmarshal([]byte(rendered), &envelope); nil != decodeErr {
        t.Fatalf("failed to decode the envelope: %v, rendered %q", decodeErr, rendered)
    }

    if 1 != len(envelope.Data.Items) {
        t.Fatalf("expected one item, got %d", len(envelope.Data.Items))
    }

    item := envelope.Data.Items[0]
    if 5 != item.Priority || 1 != item.Order {
        t.Fatalf("expected priority 5 and order 1, got %d and %d", item.Priority, item.Order)
    }

    if "" == item.Requirements["id"] || "1" != item.Defaults["id"] || "catalog" != item.Attributes["section"] {
        t.Fatalf("expected the discriminator maps to travel, got %+v", item)
    }

    verboseRendered, verboseErr := runDebugCommand(
        &RouterCommand{},
        newTestRuntime(serviceContainer),
        []string{"--format=table", "--table-width=400", "--verbose"},
    )
    if nil != verboseErr {
        t.Fatalf("expected no error, got %v", verboseErr)
    }

    verboseRow := debugTableBlockRow(verboseRendered, "ROUTES")
    if 1 != len(verboseRow) {
        t.Fatalf("expected one verbose row, got %d in %q", len(verboseRow), verboseRendered)
    }

    if false == strings.HasPrefix(verboseRow[0][8], "id=") || "id=1" != verboseRow[0][9] || false == strings.Contains(verboseRow[0][10], "section=catalog") {
        t.Fatalf("expected the compact discriminator cells, got %v", verboseRow[0])
    }
}

func TestRouterCommand_TiedPatternAndMethodsRowsKeepTheRegistrationOrder(t *testing.T) {
    router := http.NewRouter()

    for index := 0; index < 16; index++ {
        router.Handle(
            "/tied",
            func(
                runtimeInstance containercontract.Runtime,
                writer nethttp.ResponseWriter,
                request httpcontract.Request,
            ) (httpcontract.Response, error) {
                return nil, nil
            },
            http.RouteOptions{
                Name:    fmt.Sprintf("tied.%02d", index),
                Methods: []string{nethttp.MethodGet},
                Host:    fmt.Sprintf("host%02d.example.com", index),
            },
        )
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    serviceContainer.MustRegister(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) {
            return router, nil
        },
        container.RegisterOptions{},
    )

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        newTestRuntime(serviceContainer),
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    envelope := decodeRouterCommandEnvelope(t, rendered)
    if 16 != len(envelope.Data.Items) {
        t.Fatalf("expected 16 rows, got %d", len(envelope.Data.Items))
    }

    for index, item := range envelope.Data.Items {
        if index+1 != item.Order {
            t.Fatalf("expected the tied rows in registration order, row %d carries order %d", index, item.Order)
        }
    }
}

func TestRouterCommand_KeepsTheDocumentWhenAnAttributeCannotBeSerialized(t *testing.T) {
    router := http.NewRouter()
    router.Handle(
        "/probe",
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            return nil, nil
        },
        http.RouteOptions{
            Name:    "probe.route",
            Methods: []string{nethttp.MethodGet},
            Attributes: map[string]any{
                "handlerHook":   func() {},
                "allowedRoles":  []string{"admin", "auditor"},
                "requiresLogin": true,
            },
        },
    )

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) {
            return router, nil
        },
        container.RegisterOptions{},
    )

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        newTestRuntime(serviceContainer),
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected the document to be produced, got %v", runErr)
    }

    decoded := struct {
        Data struct {
            Items []struct {
                Attributes map[string]any `json:"attributes"`
            } `json:"items"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(rendered), &decoded); nil != decodeErr {
        t.Fatalf("failed to decode the rendered envelope: %v, rendered %q", decodeErr, rendered)
    }

    if 1 != len(decoded.Data.Items) {
        t.Fatalf("expected the one route, got %d in %q", len(decoded.Data.Items), rendered)
    }

    attributes := decoded.Data.Items[0].Attributes

    hookValue, hookIsText := attributes["handlerHook"].(string)
    if false == hookIsText || false == strings.HasPrefix(hookValue, "0x") {
        t.Fatalf("expected the unrepresentable attribute to degrade to its rendering, got %#v", attributes["handlerHook"])
    }

    roles, rolesAreList := attributes["allowedRoles"].([]any)
    if false == rolesAreList || 2 != len(roles) {
        t.Fatalf("expected the serializable list to keep its type, got %#v", attributes["allowedRoles"])
    }

    if true != attributes["requiresLogin"] {
        t.Fatalf("expected the serializable boolean to keep its type, got %#v", attributes["requiresLogin"])
    }
}

func TestRouterCommand_ACyclicAttributeIsRenderedAsAMarkerRatherThanKillingTheProcess(t *testing.T) {
    cyclicAttribute := map[string]any{"name": "self-referential"}
    cyclicAttribute["self"] = cyclicAttribute

    router := http.NewRouter()
    router.Handle(
        "/probe",
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            return nil, nil
        },
        http.RouteOptions{
            Name:    "probe.route",
            Methods: []string{nethttp.MethodGet},
            Attributes: map[string]any{
                "meta": cyclicAttribute,
            },
        },
    )

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) {
            return router, nil
        },
        container.RegisterOptions{},
    )

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        newTestRuntime(serviceContainer),
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected the document to be produced, got %v", runErr)
    }

    decoded := struct {
        Data struct {
            Items []struct {
                Attributes map[string]any `json:"attributes"`
            } `json:"items"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(rendered), &decoded); nil != decodeErr {
        t.Fatalf("failed to decode the rendered envelope: %v, rendered %q", decodeErr, rendered)
    }

    if 1 != len(decoded.Data.Items) {
        t.Fatalf("expected the one route, got %d in %q", len(decoded.Data.Items), rendered)
    }

    meta, metaIsMap := decoded.Data.Items[0].Attributes["meta"].(map[string]any)
    if false == metaIsMap {
        t.Fatalf("expected the cyclic attribute to stay a map, got %#v", decoded.Data.Items[0].Attributes["meta"])
    }

    if "self-referential" != meta["name"] {
        t.Fatalf("expected the rest of the attribute to survive the walk, got %#v", meta)
    }

    if errorContextCycleMarker != meta["self"] {
        t.Fatalf("expected the cycle to be rendered as %q, got %#v", errorContextCycleMarker, meta["self"])
    }
}

func TestRouterCommand_TiedRowsFollowTheRegistrationOrderAndNotTheName(t *testing.T) {
    router := http.NewRouter()

    for index := 0; index < 8; index++ {
        router.Handle(
            "/tied-reversed",
            func(
                runtimeInstance containercontract.Runtime,
                writer nethttp.ResponseWriter,
                request httpcontract.Request,
            ) (httpcontract.Response, error) {
                return nil, nil
            },
            http.RouteOptions{
                Name:    fmt.Sprintf("tied.reversed.%02d", 7-index),
                Methods: []string{nethttp.MethodGet},
                Host:    fmt.Sprintf("host%02d.example.com", index),
            },
        )
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    serviceContainer.MustRegister(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) {
            return router, nil
        },
        container.RegisterOptions{},
    )

    rendered, runErr := runDebugCommand(
        &RouterCommand{},
        newTestRuntime(serviceContainer),
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    named := struct {
        Data struct {
            Items []struct {
                Name  string `json:"name"`
                Order int    `json:"order"`
            } `json:"items"`
        } `json:"data"`
    }{}

    if decodeErr := json.Unmarshal([]byte(rendered), &named); nil != decodeErr {
        t.Fatalf("failed to decode the rendered envelope: %v, rendered %q", decodeErr, rendered)
    }

    if 8 != len(named.Data.Items) {
        t.Fatalf("expected 8 rows, got %d", len(named.Data.Items))
    }

    for index, item := range named.Data.Items {
        expectedName := fmt.Sprintf("tied.reversed.%02d", 7-index)

        if index+1 != item.Order {
            t.Fatalf("expected the tied rows in registration order, row %d carries order %d", index, item.Order)
        }

        if expectedName != item.Name {
            t.Fatalf("expected row %d to be %q, got %q — the listing followed the name, not the registration order", index, expectedName, item.Name)
        }
    }
}

func routerCommandOutput(t *testing.T, attributes map[string]any, arguments ...string) string {
    t.Helper()

    router := http.NewRouter()
    router.Handle(
        "/probe",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return nil, nil
        },
        http.RouteOptions{Name: "probe.route", Methods: []string{nethttp.MethodGet}, Attributes: attributes},
    )

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) { return router, nil },
        container.RegisterOptions{},
    )

    rendered, runErr := runDebugCommand(&RouterCommand{}, newTestRuntime(serviceContainer), arguments)
    if nil != runErr {
        t.Fatalf("expected the routes printed, got %v", runErr)
    }

    /* the table wraps a cell over several lines, its last column holds the attributes */
    lastColumn := ""
    for _, line := range strings.Split(rendered, "\n") {
        if cells := strings.Split(line, "|"); 2 < len(cells) {
            lastColumn += strings.TrimSpace(cells[len(cells)-2])
        }
    }

    return rendered + lastColumn
}

func TestRouterCommand_AStructHoldingAMapThatContainsItselfIsRenderedInBothForms(t *testing.T) {
    type holder struct{ Meta map[string]any }

    cyclic := map[string]any{}
    cyclic["self"] = cyclic

    for _, argument := range []string{"--format=json", "--verbose"} {
        rendered := routerCommandOutput(t, map[string]any{"holder": holder{Meta: cyclic}}, argument)
        if false == strings.Contains(rendered, "cycle") {
            t.Fatalf("%s: expected the cycle marker, got %s", argument, rendered)
        }
    }
}

func TestRouterCommand_RedactsTheUserInformationOfAUrlInAnAttribute(t *testing.T) {
    attributes := map[string]any{"dsn": "mysql://probe:hunter2@db/x", "nested": map[string]any{"dsn": "mysql://probe:hunter2@db/x"}, "hook": func() {},
        "list": []string{"mysql://probe:hunter2@db/x"}, "typed": map[string]string{"dsn": "mysql://probe:hunter2@db/x"},
        "struct": struct{ Dsn string }{Dsn: "mysql://probe:hunter2@db/x"}, "key": map[string]any{"mysql://probe:hunter2@db/x": 1},
        "url": url.URL{Scheme: "https", User: url.UserPassword("probe", "hunter2"), Host: "h.example"},
        "untold": struct{ Name, Key string `json:"-"` }{Name: "a", Key: "hunter2"},
        "secret": map[string]any{"password": "hunter2"}, "typedSecret": map[string]string{"password": "hunter2"},
    }

    for _, argument := range []string{"--format=json", "--verbose"} {
        rendered := routerCommandOutput(t, attributes, argument)
        if true == strings.Contains(rendered, "hunter2") || false == strings.Contains(rendered, "@db/x") {
            t.Fatalf("%s: expected the password redacted, got %s", argument, rendered)
        }
    }
}

func TestRouterCommand_KeepsTheExactNumberOfAnAttribute(t *testing.T) {
    rendered := routerCommandOutput(t, map[string]any{"limit": int64(9007199254740993)}, "--format=json")
    if false == strings.Contains(rendered, `"limit":9007199254740993`) {
        t.Fatalf("expected the exact number, got %s", rendered)
    }
}

func TestRouterCommand_TheTablePrintsAnAttributeInItsOwnTextForm(t *testing.T) {
    if rendered := routerCommandOutput(t, map[string]any{"timeout": time.Second}, "--verbose"); false == strings.Contains(rendered, "timeout=1s") {
        t.Fatalf("expected the duration as text, got %s", rendered)
    }
}

func TestRouterCommand_WithholdsThePasswordOfAValueTheEncoderRefuses(t *testing.T) {
    type refused struct {
        Password string
        Done     chan int
    }
    held := refused{Password: "hunter2"}
    attributes := map[string]any{
        "struct": held, "pointer": &held, "typed": map[string]refused{"a": held}, "list": []refused{held},
        "map": map[string]any{"role": "admin", "held": held, "plain": struct{ Password string }{Password: "hunter2"}},
    }

    for _, argument := range []string{"--format=json", "--verbose"} {
        rendered := routerCommandOutput(t, attributes, argument)
        if true == strings.Contains(rendered, "hunter2") || false == strings.Contains(rendered, "admin") {
            t.Fatalf("%s: expected the password withheld and the role printed, got %s", argument, rendered)
        }
    }
}
