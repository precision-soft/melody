package debug

import (
    "encoding/json"
    "fmt"
    "sort"
    "strings"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/http"
)

type RouterCommand struct {
}

/* RouterCommandName is the name the command registers under */
const RouterCommandName = "debug:router"

func (instance *RouterCommand) Name() string {
    return RouterCommandName
}

func (instance *RouterCommand) Description() string {
    return "list all registered HTTP routes"
}

func (instance *RouterCommand) Flags() []clicontract.Flag {
    return output.DebugFlags()
}

func (instance *RouterCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    commandClock := clockOfRuntime(runtimeInstance)
    startedAt := commandClock.Now()

    option, normalizeOptionErr := output.NormalizeOptions(output.ParseOptionsFromCommand(commandContext))
    if nil != normalizeOptionErr {
        return normalizeOptionErr
    }

    meta := output.NewMeta(
        instance.Name(),
        output.MetaConfig{
            Arguments: commandContext.Args().Slice(),
            Options:    option,
            StartedAt: startedAt,
        },
    )

    envelope := output.NewEnvelope(meta)

    router := http.RouterMustFromRuntime(runtimeInstance)
    routes := router.RouteDefinitions()

    items := make([]routeListItem, 0, len(routes))

    for index, routeDefinition := range routes {
        methods := strings.Join(routeDefinition.Methods(), ",")
        if "" == methods {
            methods = "ANY"
        }

        name := routeDefinition.Name()
        if "" == name {
            name = "-"
        }

        host := routeDefinition.Host()
        if "" == host {
            host = "*"
        }

        schemes := strings.Join(routeDefinition.Schemes(), ",")
        if "" == schemes {
            schemes = "http,https"
        }

        locales := strings.Join(routeDefinition.Locales(), ",")
        if "" == locales {
            locales = "-"
        }

        items = append(
            items,
            routeListItem{
                Methods: methods,
                Pattern: routeDefinition.Pattern(),
                Name:    name,
                /* the two discriminators the dispatch uses: the higher priority wins, then the lower registration order */
                Priority:     routeDefinition.Priority(),
                Order:        index + 1,
                Host:         host,
                Schemes:      schemes,
                Locales:      locales,
                Requirements: routeDefinition.Requirements(),
                Defaults:     routeDefinition.Defaults(),
                Attributes:   serializableRouteAttributes(routeDefinition.Attributes()),
            },
        )
    }

    /* the registration order makes the comparator total over routes sharing pattern and methods */
    sort.Slice(items, func(leftIndex int, rightIndex int) bool {
        left := items[leftIndex]
        right := items[rightIndex]

        if left.Pattern == right.Pattern {
            if left.Methods == right.Methods {
                return left.Order < right.Order
            }

            return left.Methods < right.Methods
        }

        return left.Pattern < right.Pattern
    })

    output.ApplySortOrder(items, option.Order)

    total := len(items)
    windowed, windowItemsErr := output.WindowItems(items, option.Limit, option.Offset)
    if nil != windowItemsErr {
        envelope.SetError(
            "debug.optionRefused",
            "the list window cannot be applied",
            output.ErrorConfig{
                Cause: output.NewErrorCause(windowItemsErr.Error(), nil),
            },
        )
        envelope.Meta.DurationMilliseconds = commandClock.Now().Sub(startedAt).Milliseconds()

        return output.Render(commandContext.Writer, envelope, option)
    }

    items = windowed

    if output.FormatTable == option.Format {
        builder := output.NewTableBuilder()

        summary := fmt.Sprintf(
            "ROUTES: %d total",
            total,
        )

        if len(items) != total {
            summary = fmt.Sprintf(
                "%s | %d shown",
                summary,
                len(items),
            )
        }

        builder.AddSummaryLine(summary)

        columns := []string{"methods", "pattern", "name", "priority", "order", "host", "schemes", "locales"}
        if true == option.Verbose {
            columns = append(columns, "requirements", "defaults", "attributes")
        }

        block := builder.AddBlock(
            "ROUTES",
            columns,
        )

        for _, item := range items {
            cells := []string{
                item.Methods,
                item.Pattern,
                item.Name,
                fmt.Sprintf("%d", item.Priority),
                fmt.Sprintf("%d", item.Order),
                item.Host,
                item.Schemes,
                item.Locales,
            }

            if true == option.Verbose {
                cells = append(
                    cells,
                    renderCompactStringMap(item.Requirements),
                    renderCompactStringMap(item.Defaults),
                    renderCompactAnyMap(item.Attributes),
                )
            }

            block.AddRow(cells)
        }

        envelope.Table = builder.Build()
    } else {
        envelope.Data = output.NewListPayload(
            items,
            output.ListPayloadConfig{
                Total:  total,
                Limit:  option.Limit,
                Offset: option.Offset,
            },
        )
    }

    envelope.Meta.DurationMilliseconds = commandClock.Now().Sub(startedAt).Milliseconds()

    return output.Render(commandContext.Writer, envelope, option)
}

type routeListItem struct {
    Methods      string            `json:"methods"`
    Pattern      string            `json:"pattern"`
    Name         string            `json:"name"`
    Priority     int               `json:"priority"`
    Order        int               `json:"order"`
    Host         string            `json:"host"`
    Schemes      string            `json:"schemes"`
    Locales      string            `json:"locales"`
    Requirements map[string]string `json:"requirements"`
    Defaults     map[string]string `json:"defaults"`
    Attributes   map[string]any    `json:"attributes"`
}

func renderCompactStringMap(values map[string]string) string {
    if 0 == len(values) {
        return "-"
    }

    keys := make([]string, 0, len(values))
    for key := range values {
        keys = append(keys, key)
    }

    sort.Strings(keys)

    pairs := make([]string, 0, len(keys))
    for _, key := range keys {
        pairs = append(pairs, key+"="+values[key])
    }

    return strings.Join(pairs, ",")
}

/* serializableRouteAttributes keeps the document producible whatever a route carries: a value that marshals is kept as it is, and one that cannot is rendered as the %v text the verbose table prints. The cycle-guarded walk runs first, keeping the noise keys, so a self-referencing attribute becomes a marker instead of recursing through fmt. */
func serializableRouteAttributes(values map[string]any) map[string]any {
    if 0 == len(values) {
        return values
    }

    projected := make(map[string]any, len(values))
    for key, value := range values {
        cycleSafeValue := sanitizeErrorContextValueTracked(
            value,
            map[errorContextVisitKey]struct{}{},
            0,
            true,
        )

        if _, marshalErr := json.Marshal(cycleSafeValue); nil != marshalErr {
            projected[key] = fmt.Sprintf("%v", cycleSafeValue)

            continue
        }

        projected[key] = cycleSafeValue
    }

    return projected
}

func renderCompactAnyMap(values map[string]any) string {
    if 0 == len(values) {
        return "-"
    }

    stringValues := make(map[string]string, len(values))
    for key, value := range values {
        stringValues[key] = fmt.Sprintf("%v", value)
    }

    return renderCompactStringMap(stringValues)
}

var _ clicontract.Command = (*RouterCommand)(nil)
