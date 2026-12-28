package debugcommand

import (
    "bytes"
    "encoding/json"
    "errors"
    "fmt"
    "reflect"
    "sort"
    "strings"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/debug"
    "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/textvalue"
)

type RouterCommand struct {
}

func (instance *RouterCommand) Name() string {
    return debug.RouterCommandName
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
            Options:   option,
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

        attributes, attributeTexts := serializableRouteAttributes(routeDefinition.Attributes())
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
                Attributes:   attributes,

                attributeTexts: attributeTexts,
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
    windowed := windowOf(items, option)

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
                    renderCompactStringMap(item.attributeTexts),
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

    /* attributeTexts is what the table prints: each attribute in its own text form, a duration as 1s */
    attributeTexts map[string]string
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

/* serializableRouteAttributes keeps the document producible whatever a route carries. The cycle-guarded walk runs first, keeping the noise keys, so a self-referencing attribute becomes a marker instead of recursing through fmt. */
func serializableRouteAttributes(values map[string]any) (map[string]any, map[string]string) {
    if 0 == len(values) {
        return values, nil
    }

    texts := make(map[string]string, len(values))
    projected := make(map[string]any, len(values))
    for key, value := range values {
        projected[key], texts[key] = projectedRouteAttribute(sanitizeErrorContextValueTracked(
            value,
            map[errorContextVisitKey]struct{}{},
            0,
            true,
        ))
    }

    return projected, texts
}

/* projectedRouteAttribute answers the value the document carries and the text the table prints */
func projectedRouteAttribute(cycleSafeValue any) (any, string) {
    text := internal.RedactUrlUserInfoInText(textvalue.Render(cycleSafeValue))
    _, isStringer := cycleSafeValue.(fmt.Stringer)

    encoded, marshalErr := json.Marshal(cycleSafeValue)
    if nil != marshalErr {
        if true == isStringer {
            return text, text
        }

        return projectedRefusedAttribute(cycleSafeValue, text, marshalErr)
    }

    /* the walk below knows only the shapes json decodes to, so a struct or a typed list is read in its encoded form; UseNumber keeps an integer past 2^53 exact */
    decoded := (any)(nil)
    decoder := json.NewDecoder(bytes.NewReader(encoded))
    decoder.UseNumber()
    if decodeErr := decoder.Decode(&decoded); nil != decodeErr {
        encodedText := internal.RedactUrlUserInfoInText(string(encoded))

        return encodedText, encodedText
    }

    withheld := sanitizeErrorContextValueTracked(decoded, map[errorContextVisitKey]struct{}{}, 0, true)
    projected := redactErrorContextStringLeaves(withheld)

    /* the text a type gives itself is printed; any other value is printed as encoded, where a secret is found by its name or kept back by its type */
    if false == isStringer || false == reflect.DeepEqual(decoded, withheld) {
        text = internal.RedactUrlUserInfoInText(textvalue.Render(projected))
    }

    return projected, text
}

/* projectedRefusedAttribute answers a value the encoder refuses: a map or a list by its elements, any other shape by its type and the reason alone, since its text would print a field named password */
func projectedRefusedAttribute(refused any, text string, refusal error) (any, string) {
    switch typed := refused.(type) {
    case map[string]any:
        elements := make(map[string]any, len(typed))
        for key, element := range typed {
            elements[internal.RedactUrlUserInfoInText(key)], _ = projectedRouteAttribute(element)
        }

        return elements, internal.RedactUrlUserInfoInText(textvalue.Render(elements))
    case []any:
        elements := make([]any, 0, len(typed))
        for _, element := range typed {
            projected, _ := projectedRouteAttribute(element)
            elements = append(elements, projected)
        }

        return elements, internal.RedactUrlUserInfoInText(textvalue.Render(elements))
    }

    switch reflect.ValueOf(refused).Kind() {
    case reflect.Struct, reflect.Map, reflect.Slice, reflect.Array, reflect.Pointer:
        name := fmt.Sprintf("%T", refused)

        /* the error of a type's own MarshalJSON may quote the value */
        unsupportedType, unsupportedValue := (*json.UnsupportedTypeError)(nil), (*json.UnsupportedValueError)(nil)
        if true == errors.As(refusal, &unsupportedType) || true == errors.As(refusal, &unsupportedValue) {
            name += ": " + refusal.Error()
        }

        return "<" + name + ">", "<" + name + ">"
    }

    return text, text
}

var _ clicontract.Command = (*RouterCommand)(nil)
