package debug

import (
    "bytes"
    "context"
    "encoding"
    "encoding/json"
    "fmt"
    "reflect"
    "slices"
    "sort"
    "strings"
    "unicode/utf8"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
)

/* ContainerCommand describes the container it was built over: the application hands it its own at registration, since a runtime reaches no container. */
type ContainerCommand struct {
    serviceContainer containercontract.Container
}

func NewContainerCommand(serviceContainer containercontract.Container) *ContainerCommand {
    if true == exception.IsNil(serviceContainer) {
        exception.Panic(
            exception.NewError("container may not be nil on the container command", nil, nil),
        )
    }

    return &ContainerCommand{
        serviceContainer: serviceContainer,
    }
}

/* ContainerCommandName is the name the command registers under */
const ContainerCommandName = "debug:container"

func (instance *ContainerCommand) Name() string {
    return ContainerCommandName
}

func (instance *ContainerCommand) Description() string {
    return "list container services"
}

const containerCommandBuildFlagName = "build"

func (instance *ContainerCommand) Flags() []clicontract.Flag {
    return append(
        output.DebugFlags(),
        &clicontract.BoolFlag{
            Name:  containerCommandBuildFlagName,
            Usage: "build every listed service and report the failures with their causes",
            Value: false,
        },
    )
}

/* serviceDescriptionReporter is asked for, not required: a container without it is listed by name alone. */
type serviceDescriptionReporter interface {
    ServiceDescriptions() []containercontract.ServiceDescription
}

func (instance *ContainerCommand) Run(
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

    /* the zero value is constructible without a container; the refusal travels through the envelope, as debug:middleware's does */
    if true == exception.IsNil(instance.serviceContainer) {
        envelope.SetError("debug.containerNil", "the container command was built without a container: build it with NewContainerCommand", output.ErrorConfig{})
        envelope.Meta.DurationMilliseconds = commandClock.Now().Sub(startedAt).Milliseconds()

        return output.Render(commandContext.Writer, envelope, option)
    }

    serviceContainer := instance.serviceContainer

    serviceName := ""
    arguments := commandContext.Args().Slice()
    if 0 < len(arguments) {
        serviceName = arguments[0]
    }

    if "" != serviceName {
        instance.populateSingleService(
            runtimeInstance.Context(),
            serviceContainer,
            runtimeInstance.Scope(),
            serviceName,
            option,
            &envelope,
        )

        envelope.Meta.DurationMilliseconds = commandClock.Now().Sub(startedAt).Milliseconds()

        return output.Render(commandContext.Writer, envelope, option)
    }

    if true == commandContext.Bool(containerCommandBuildFlagName) {
        instance.populateServiceList(
            runtimeInstance.Context(),
            serviceContainer,
            runtimeInstance.Scope(),
            option,
            &envelope,
        )
    } else {
        instance.describeServiceList(
            serviceContainer,
            option,
            &envelope,
        )
    }

    envelope.Meta.DurationMilliseconds = commandClock.Now().Sub(startedAt).Milliseconds()

    return output.Render(commandContext.Writer, envelope, option)
}

type containerServiceDescriptionItem struct {
    Name     string                        `json:"name"`
    Lifetime string                        `json:"lifetime"`
    IsBuilt  bool                          `json:"isBuilt"`
    TypeName string                        `json:"typeName"`
    Teardown *containerServiceTeardownItem `json:"teardown,omitempty"`
}

/* describeServiceList is the default listing and runs no provider; a container without the descriptions door is listed by name with a warning. */
func (instance *ContainerCommand) describeServiceList(
    serviceContainer containercontract.Container,
    options output.Options,
    envelope *output.Envelope,
) {
    items := ([]containerServiceDescriptionItem)(nil)

    if reporter, isReporter := serviceContainer.(serviceDescriptionReporter); true == isReporter {
        descriptions := reporter.ServiceDescriptions()

        items = make([]containerServiceDescriptionItem, 0, len(descriptions))
        for _, description := range descriptions {
            items = append(
                items,
                containerServiceDescriptionItem{
                    Name:     description.Name,
                    Lifetime: description.Lifetime,
                    IsBuilt:  description.IsBuilt,
                    TypeName: description.TypeName,
                },
            )
        }
    } else {
        envelope.AddWarning(
            "debug.noDescriptions",
            "container does not describe its registrations; listing the container-lifetime names alone",
            map[string]any{
                "containerType": fmt.Sprintf("%T", serviceContainer),
            },
        )

        names := serviceContainer.Names()

        items = make([]containerServiceDescriptionItem, 0, len(names))
        for _, name := range names {
            items = append(
                items,
                containerServiceDescriptionItem{
                    Name:     name,
                    Lifetime: containercontract.ServiceLifetimeContainer,
                },
            )
        }
    }

    /* ordered by name as the --build sweep is, so one --limit and --offset name the same services on both */
    slices.SortStableFunc(items, func(left containerServiceDescriptionItem, right containerServiceDescriptionItem) int {
        return strings.Compare(left.Name, right.Name)
    })

    output.ApplySortOrder(items, options.Order)

    total := len(items)
    windowed, windowItemsErr := output.WindowItems(items, options.Limit, options.Offset)
    if nil != windowItemsErr {
        envelope.SetError(
            "debug.optionRefused",
            "the list window cannot be applied",
            output.ErrorConfig{
                Cause: output.NewErrorCause(windowItemsErr.Error(), nil),
            },
        )

        return
    }

    items = windowed

    view := newTeardownView(serviceContainer)
    shownNames := make(map[string]struct{}, len(items))

    for index := range items {
        items[index].Teardown = view.forService(items[index].Name, items[index].Lifetime)

        if containercontract.ServiceLifetimeContainer == items[index].Lifetime {
            shownNames[items[index].Name] = struct{}{}
        }
    }

    if output.FormatTable == options.Format {
        builder := output.NewTableBuilder()

        summary := fmt.Sprintf(
            "SERVICES: %d total",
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

        containerBlock := builder.AddBlock(
            "SERVICES (CONTAINER)",
            []string{"name", "state", "type"},
        )

        scopedItems := make([]containerServiceDescriptionItem, 0)

        for _, item := range items {
            if containercontract.ServiceLifetimeScoped == item.Lifetime {
                scopedItems = append(scopedItems, item)
                continue
            }

            containerBlock.AddRow([]string{item.Name, renderServiceDescriptionState(item), item.TypeName})
        }

        if 0 < len(scopedItems) {
            scopedBlock := builder.AddBlock(
                "SERVICES (SCOPED)",
                []string{"name", "state", "type"},
            )

            for _, item := range scopedItems {
                scopedBlock.AddRow([]string{item.Name, renderServiceDescriptionState(item), item.TypeName})
            }
        }

        view.addBlock(builder, shownNames)

        envelope.Table = builder.Build()

        return
    }

    envelope.Data = output.NewListPayload(
        items,
        output.ListPayloadConfig{
            Total:  total,
            Limit:  options.Limit,
            Offset: options.Offset,
        },
    )
}

/* nil on a service the plan does not list, so the json document omits the key */
type containerServiceTeardownItem struct {
    Wave         int      `json:"wave"`
    Node         string   `json:"node"`
    ClosedBefore []string `json:"closedBefore"`
    ClosedAfter  []string `json:"closedAfter"`
    Ordering     string   `json:"ordering"`
    Group        int      `json:"group"`
}

/* teardownView is the plan read once per command, rendered as the block and carried per service in every form the command answers. A node's ordering is read on both its dependencies and its dependents. A container without the door has no view. */
type teardownView struct {
    entries   []containercontract.TeardownPlanEntry
    byNodeKey map[string]*containerServiceTeardownItem
    aliasesOf map[string][]string
    inWaves   bool
}

/* as TeardownPlanEntry documents it */
const teardownNameNodeKeyPrefix = "service:"

const teardownTypeNodeKeyPrefix = "type:"

/* newTeardownView answers nil for a container without the door or with nothing built; every reader tolerates the nil. */
func newTeardownView(serviceContainer containercontract.Container) *teardownView {
    planned, carriesPlan := serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
        TeardownRunsInWaves() bool
    })
    if false == carriesPlan {
        return nil
    }

    entries := planned.TeardownPlan()
    if 0 == len(entries) {
        return nil
    }

    byNodeKey := make(map[string]*containerServiceTeardownItem, len(entries))
    aliasesOf := make(map[string][]string, len(entries))

    for _, entry := range entries {
        item := &containerServiceTeardownItem{
            Wave:         entry.WaveIndex,
            Node:         readableNodeKey(entry.NodeKey),
            ClosedBefore: readableAliases(entry.Dependencies),
            ClosedAfter:  []string{},
            Group:        entry.SerialGroup,
        }

        byNodeKey[entry.NodeKey] = item

        /* an alias answers with the item of the node it was collapsed onto */
        for _, alias := range entry.Aliases {
            byNodeKey[alias] = item
        }

        aliasesOf[entry.NodeKey] = entry.Aliases
    }

    /* the plan states each edge at its dependent, so the dependents are derived here */
    for _, entry := range entries {
        for _, dependencyKey := range entry.Dependencies {
            dependency, listed := byNodeKey[dependencyKey]
            if false == listed {
                continue
            }

            dependency.ClosedAfter = append(dependency.ClosedAfter, readableNodeKey(entry.NodeKey))
        }
    }

    for _, entry := range entries {
        item := byNodeKey[entry.NodeKey]

        sort.Strings(item.ClosedAfter)

        item.Ordering = "proved"
        if 0 == len(item.ClosedBefore) && 0 == len(item.ClosedAfter) {
            item.Ordering = "none"
        }

        if true == entry.Cycle {
            item.Ordering = "cycle"
        }
    }

    return &teardownView{
        entries:   entries,
        byNodeKey: byNodeKey,
        aliasesOf: aliasesOf,
        inWaves:   planned.TeardownRunsInWaves(),
    }
}

/* forService answers the teardown item of a container service filed under its name; nil for a name the plan does not list and for a scoped registration, which may share its name with a built container service but has no node. */
func (instance *teardownView) forService(serviceName string, lifetime string) *containerServiceTeardownItem {
    if nil == instance || containercontract.ServiceLifetimeScoped == lifetime {
        return nil
    }

    return instance.byNodeKey[teardownNameNodeKeyPrefix+serviceName]
}

/* readableAliases renders an alias node key readably: a type key is shown as the type's string, not the raw package path and NUL. */
func readableAliases(aliases []string) []string {
    readable := make([]string, 0, len(aliases))

    for _, alias := range aliases {
        readable = append(readable, readableNodeKey(alias))
    }

    return readable
}

func readableNodeKey(nodeKey string) string {
    if true == strings.HasPrefix(nodeKey, teardownTypeNodeKeyPrefix) {
        if separator := strings.LastIndex(nodeKey, "\x00"); 0 <= separator {
            return teardownTypeNodeKeyPrefix + nodeKey[separator+1:]
        }
    }

    return nodeKey
}

/* addBlock renders the plan for the nodes the listing shows: a name node when any of its names is in the window, a type-only node always. The wave index is the plan's, not the window's. The window holds the container services shown, never a scoped registration. */
func (instance *teardownView) addBlock(builder *output.TableBuilder, shownNames map[string]struct{}) {
    if nil == instance {
        return
    }

    rows := make([][]string, 0, len(instance.entries))

    for _, entry := range instance.entries {
        if true == strings.HasPrefix(entry.NodeKey, teardownNameNodeKeyPrefix) && false == instance.isShown(entry, shownNames) {
            continue
        }

        item := instance.byNodeKey[entry.NodeKey]

        node := readableNodeKey(entry.NodeKey)
        if 0 < len(entry.Aliases) {
            node = fmt.Sprintf("%s (also %s)", node, strings.Join(readableAliases(entry.Aliases), ", "))
        }

        /* a group is printed by its number, empty for a service in none: two rows sharing it close one after the other */
        group := ""
        if 0 != item.Group {
            group = fmt.Sprintf("%d", item.Group)
        }

        rows = append(
            rows,
            []string{
                fmt.Sprintf("%d", entry.WaveIndex),
                node,
                strings.Join(item.ClosedBefore, ", "),
                item.Ordering,
                strings.Join(item.ClosedAfter, ", "),
                group,
            },
        )
    }

    if 0 == len(rows) {
        return
    }

    title := "TEARDOWN (SEQUENTIAL)"
    if true == instance.inWaves {
        title = "TEARDOWN (DEPENDENCY WAVES)"
    }

    teardownBlock := builder.AddBlock(
        title,
        []string{"wave", "node", "closed before", "ordering", "closed after", "group"},
    )

    for _, row := range rows {
        teardownBlock.AddRow(row)
    }
}

func (instance *teardownView) isShown(entry containercontract.TeardownPlanEntry, shownNames map[string]struct{}) bool {
    if _, shown := shownNames[strings.TrimPrefix(entry.NodeKey, teardownNameNodeKeyPrefix)]; true == shown {
        return true
    }

    for _, alias := range entry.Aliases {
        if false == strings.HasPrefix(alias, teardownNameNodeKeyPrefix) {
            continue
        }

        if _, shown := shownNames[strings.TrimPrefix(alias, teardownNameNodeKeyPrefix)]; true == shown {
            return true
        }
    }

    return false
}

func renderServiceDescriptionState(item containerServiceDescriptionItem) string {
    if true == item.IsBuilt {
        return "built"
    }

    return "registered"
}

type containerServiceListItem struct {
    Name             string                        `json:"name"`
    Lifetime         string                        `json:"lifetime"`
    TypeName         string                        `json:"typeName"`
    ErrorString      string                        `json:"error"`
    ErrorCauseChain  []string                      `json:"errorCauseChain"`
    ErrorContextJson string                        `json:"errorContextJson"`
    NotBuilt         string                        `json:"notBuilt,omitempty"`
    Teardown         *containerServiceTeardownItem `json:"teardown,omitempty"`
}

/* ContainerSweepNotBuiltNeedsRequest is the reason the --build sweep gives a scoped registration that needs a request-phase service, which a console run cannot answer: it is listed as not built and counts as no failure. */
const ContainerSweepNotBuiltNeedsRequest = "not built: needs a request"

/* ContainerSweepNotBuiltPhaseValueNotInstalled is the reason the --build sweep gives a scoped registration that needs a phase service the console run is allowed to hold but did not install, the security context of a run that set none: it is listed as not built and counts as no failure. */
const ContainerSweepNotBuiltPhaseValueNotInstalled = "not built: needs a phase value the run did not install"

type containerServiceDetails struct {
    Name             string                        `json:"name"`
    Lifetime         string                        `json:"lifetime"`
    TypeName         string                        `json:"typeName"`
    ErrorString      string                        `json:"error"`
    ErrorCauseChain  []string                      `json:"errorCauseChain"`
    ErrorContextJson string                        `json:"errorContextJson"`
    NotBuilt         string                        `json:"notBuilt,omitempty"`
    Teardown         *containerServiceTeardownItem `json:"teardown,omitempty"`
}

/* providerErrorText is the failure line of a provider's error, its url and dsn passwords redacted as debug:parameters masks secrets, and never empty, so an error with no message still reads as a failure */
func providerErrorText(getErr error) string {
    errorText := internal.RedactUrlUserInfoInText(getErr.Error())
    if "" == errorText {
        return fmt.Sprintf("%T with an empty message", getErr)
    }

    return errorText
}

func redactedCauseChain(causeChain []string) []string {
    for index, cause := range causeChain {
        causeChain[index] = internal.RedactUrlUserInfoInText(cause)
    }

    return causeChain
}

/* errorCauseChainDepth bounds the links the report walks, for the cause chain and its context alike: a cycle guard for an Unwrap of the application's own that never ends, on a development command whose reader wants the first causes, so no deployment tunes it. */
const errorCauseChainDepth = 9

func resolveErrorContextJson(resolveErr error, options output.Options) string {
    if nil == resolveErr {
        return emptyErrorContextJsonForFormat(options)
    }

    /* the context is read through the ContextProvider contract from the first link that has one, breadth-first over the chain and bounded like it: a provider without a context answers an empty map */
    contextValue := firstErrorContextInChain(resolveErr)
    if nil == contextValue {
        return emptyErrorContextJsonForFormat(options)
    }

    /* sanitized before marshalling, because both fallbacks below print the value they were handed */
    keepNoiseKeys := 3 <= options.VerbosityLevel
    redactedContext := sanitizeErrorContextValueTracked(contextValue, map[errorContextVisitKey]struct{}{}, 0, keepNoiseKeys)

    normalizedContextBytes, normalizeMarshalErr := json.Marshal(redactedContext)
    if nil != normalizeMarshalErr {
        return unrepresentableErrorContextForFormat(redactedContext, options)
    }

    normalizedContext := (any)(nil)
    /* UseNumber keeps an integer past 2^53 exact, as the sibling decode does */
    normalizeDecoder := json.NewDecoder(bytes.NewReader(normalizedContextBytes))
    normalizeDecoder.UseNumber()
    normalizeUnmarshalErr := normalizeDecoder.Decode(&normalizedContext)
    if nil != normalizeUnmarshalErr {
        fallbackString := internal.RedactUrlUserInfoInText(fmt.Sprintf("%s", normalizedContextBytes))

        return truncateErrorContextForFormat(fallbackString, options)
    }

    /* the string leaves are redacted before the marshal and the cut, so a cut cannot hide a secret from the redactor and the json still parses */
    sanitizedContext := redactErrorContextStringLeaves(sanitizeErrorContextValueTracked(normalizedContext, map[errorContextVisitKey]struct{}{}, 0, keepNoiseKeys))

    contextJsonBytes, marshalErr := json.Marshal(sanitizedContext)
    if nil != marshalErr {
        return unrepresentableErrorContextForFormat(sanitizedContext, options)
    }

    return truncateErrorContextForFormat(string(contextJsonBytes), options)
}

/* firstErrorContextInChain answers the context of the first link that carries one, within the cause chain's depth bound, and nil when none does. */
func firstErrorContextInChain(resolveErr error) map[string]any {
    for _, linkContext := range exception.BuildCauseContextChain(resolveErr, errorCauseChainDepth) {
        if 0 < len(linkContext) {
            return linkContext
        }
    }

    return nil
}

/* emptyErrorContextJsonForFormat answers the absence of a context in the format's grammar: "{}" in json, so the field always parses, and an empty cell in the table. */
func emptyErrorContextJsonForFormat(options output.Options) string {
    if output.FormatTable == options.Format {
        return ""
    }

    return "{}"
}

/* unrepresentableErrorContextForFormat answers a context json.Marshal refuses in the format's grammar: in json an object carrying the rendering under a key, so the field always parses; in the table the bare rendering. */
func unrepresentableErrorContextForFormat(contextValue any, options output.Options) string {
    rendered := internal.RedactUrlUserInfoInText(fmt.Sprintf("%v", contextValue))

    if output.FormatTable == options.Format {
        return truncateErrorContextForFormat(rendered, options)
    }

    rawBytes, marshalErr := json.Marshal(
        map[string]string{
            "raw": rendered,
        },
    )
    if nil != marshalErr {
        return emptyErrorContextJsonForFormat(options)
    }

    return string(rawBytes)
}

func redactErrorContextStringLeaves(value any) any {
    switch typed := value.(type) {
    case string:
        return internal.RedactUrlUserInfoInText(typed)
    case map[string]any:
        redacted := make(map[string]any, len(typed))
        for key, itemValue := range typed {
            redacted[key] = redactErrorContextStringLeaves(itemValue)
        }

        return redacted
    case []any:
        redacted := make([]any, 0, len(typed))
        for _, itemValue := range typed {
            redacted = append(redacted, redactErrorContextStringLeaves(itemValue))
        }

        return redacted
    default:
        return value
    }
}

/* empty rather than nil, so the field is an array on every row */
func normalizeErrorCauseChain(causeChain []string) []string {
    if nil == causeChain {
        return []string{}
    }

    return causeChain
}

/* truncateErrorContextForFormat truncates the table cell only: a cut json fragment would not parse. */
func truncateErrorContextForFormat(value string, options output.Options) string {
    if output.FormatTable != options.Format {
        return value
    }

    return truncateTableCellValueByVerbosity(value, options.VerbosityLevel)
}

/* resolveErrorCauseChain walks the causes below the resolution error's own message, so the report names why the build failed. */
func resolveErrorCauseChain(resolveErr error) []string {
    if nil == resolveErr {
        return nil
    }

    /* built from the failure with the head dropped, since BuildCauseChain walks both unwrap shapes */
    chain := exception.BuildCauseChain(resolveErr, errorCauseChainDepth)
    if 1 >= len(chain) {
        return nil
    }

    return chain[1:]
}

/* sweepRegistration is one registration the --build sweep resolves, with the lifetime it was registered under: a scoped registration sharing a name with a container service is a registration of its own. */
type sweepRegistration struct {
    name     string
    lifetime string
}

/* populateServiceList is the --build sweep: every windowed service is resolved and each failure reports its causes. A scoped registration resolves through the run's own scope. */
func (instance *ContainerCommand) populateServiceList(
    ctx context.Context,
    serviceContainer containercontract.Container,
    runScope containercontract.Scope,
    options output.Options,
    envelope *output.Envelope,
) {
    registrations := ([]sweepRegistration)(nil)

    if reporter, isReporter := serviceContainer.(serviceDescriptionReporter); true == isReporter {
        descriptions := reporter.ServiceDescriptions()

        registrations = make([]sweepRegistration, 0, len(descriptions))
        for _, description := range descriptions {
            registrations = append(registrations, sweepRegistration{name: description.Name, lifetime: description.Lifetime})
        }
    } else {
        for _, name := range serviceContainer.Names() {
            registrations = append(registrations, sweepRegistration{name: name, lifetime: containercontract.ServiceLifetimeContainer})
        }
    }

    /* sorted stably, so two registrations of one name keep the description's order */
    slices.SortStableFunc(registrations, func(left sweepRegistration, right sweepRegistration) int {
        return strings.Compare(left.name, right.name)
    })

    output.ApplySortOrder(registrations, options.Order)

    total := len(registrations)

    selected, windowItemsErr := output.WindowItems(registrations, options.Limit, options.Offset)
    if nil != windowItemsErr {
        envelope.SetError(
            "debug.optionRefused",
            "the list window cannot be applied",
            output.ErrorConfig{
                Cause: output.NewErrorCause(windowItemsErr.Error(), nil),
            },
        )

        return
    }

    okItems := make([]containerServiceListItem, 0, len(selected))
    errorItems := make([]containerServiceListItem, 0, len(selected))
    notBuiltItems := make([]containerServiceListItem, 0)

    /* the position of each item in the window, so the json page keeps the order --order chose */
    okPositions := make([]int, 0, len(selected))
    errorPositions := make([]int, 0, len(selected))
    notBuiltPositions := make([]int, 0)

    /* read after the sweep, since the plan lists what is built */
    shownNames := make(map[string]struct{}, len(selected))

    for position, registration := range selected {
        name := registration.name

        if containercontract.ServiceLifetimeContainer == registration.lifetime {
            shownNames[name] = struct{}{}
        }

        serviceInstance, getErr := resolveServiceForLifetime(ctx, serviceContainer, runScope, name, registration.lifetime)

        if notBuiltReason := sweepNotBuiltReason(getErr, registration.lifetime); "" != notBuiltReason {
            notBuiltItems = append(notBuiltItems, containerServiceListItem{
                Name:             name,
                Lifetime:         registration.lifetime,
                ErrorCauseChain:  []string{},
                ErrorContextJson: emptyErrorContextJsonForFormat(options),
                NotBuilt:         notBuiltReason,
            })
            notBuiltPositions = append(notBuiltPositions, position)

            continue
        }

        typeName := ""
        errorString := ""
        errorContextJson := emptyErrorContextJsonForFormat(options)
        errorCauseChain := []string{}

        if nil != getErr {
            errorString = providerErrorText(getErr)
            errorCauseChain = redactedCauseChain(normalizeErrorCauseChain(resolveErrorCauseChain(getErr)))
            errorContextJson = resolveErrorContextJson(getErr, options)
        }

        if nil != serviceInstance {
            typeName = fmt.Sprintf("%T", serviceInstance)
        }

        item := containerServiceListItem{
            Name:             name,
            Lifetime:         registration.lifetime,
            TypeName:         typeName,
            ErrorString:      errorString,
            ErrorCauseChain:  errorCauseChain,
            ErrorContextJson: errorContextJson,
        }

        if "" != item.ErrorString {
            errorItems = append(errorItems, item)
            errorPositions = append(errorPositions, position)
        } else {
            okItems = append(okItems, item)
            okPositions = append(okPositions, position)
        }
    }

    view := newTeardownView(serviceContainer)

    for index := range okItems {
        okItems[index].Teardown = view.forService(okItems[index].Name, okItems[index].Lifetime)
    }

    for index := range errorItems {
        errorItems[index].Teardown = view.forService(errorItems[index].Name, errorItems[index].Lifetime)
    }

    reportServiceSweepFailures(errorItems, envelope)

    if output.FormatTable == options.Format {
        builder := output.NewTableBuilder()
        shown := len(okItems) + len(errorItems) + len(notBuiltItems)

        summary := fmt.Sprintf(
            "SERVICES: %d total",
            total,
        )

        /* the shown count precedes the ok/error split, which covers the windowed services only */
        if shown != total {
            summary = fmt.Sprintf(
                "%s | %d shown",
                summary,
                shown,
            )
        }

        summary = fmt.Sprintf(
            "%s | %d ok | %d error",
            summary,
            len(okItems),
            len(errorItems),
        )

        if 0 < len(notBuiltItems) {
            summary = fmt.Sprintf(
                "%s | %d not built",
                summary,
                len(notBuiltItems),
            )
        }

        builder.AddSummaryLine(summary)

        okBlock := builder.AddBlock(
            "SERVICES (OK)",
            []string{"name", "type"},
        )

        for _, item := range okItems {
            okBlock.AddRow([]string{item.Name, item.TypeName})
        }

        hasAnyType := false
        for _, item := range errorItems {
            if "" != item.TypeName {
                hasAnyType = true
                break
            }
        }

        if 0 < len(errorItems) {
            if true == hasAnyType {
                errorBlock := builder.AddBlock(
                    "SERVICES (ERROR)",
                    []string{"name", "type", "error"},
                )

                for _, item := range errorItems {
                    errorBlock.AddRow([]string{output.TableRowSeparatorToken})

                    rows := buildContainerServiceTableRows(item, options)
                    for _, row := range rows {
                        errorBlock.AddRow([]string{row[0], row[1], row[2]})
                    }

                    errorBlock.AddRow([]string{output.TableRowSeparatorToken})
                }
            } else {
                errorBlock := builder.AddBlock(
                    "SERVICES (ERROR)",
                    []string{"name", "error"},
                )

                for _, item := range errorItems {
                    errorBlock.AddRow([]string{output.TableRowSeparatorToken})

                    errorLines := buildContainerServiceErrorLines(item, options.VerbosityLevel)

                    for index := 0; index < len(errorLines); index++ {
                        nameCell := ""
                        if 0 == index {
                            nameCell = item.Name
                        }

                        errorBlock.AddRow([]string{nameCell, errorLines[index]})
                    }

                    errorBlock.AddRow([]string{output.TableRowSeparatorToken})
                }
            }
        }

        if 0 < len(notBuiltItems) {
            notBuiltBlock := builder.AddBlock(
                "SERVICES (NOT BUILT)",
                []string{"name", "reason"},
            )

            for _, item := range notBuiltItems {
                notBuiltBlock.AddRow([]string{item.Name, item.NotBuilt})
            }
        }

        view.addBlock(builder, shownNames)

        envelope.Table = builder.Build()

        return
    }

    combined := make([]containerServiceListItem, len(selected))
    for index, item := range okItems {
        combined[okPositions[index]] = item
    }
    for index, item := range errorItems {
        combined[errorPositions[index]] = item
    }
    for index, item := range notBuiltItems {
        combined[notBuiltPositions[index]] = item
    }

    envelope.Data = output.NewListPayload(
        combined,
        output.ListPayloadConfig{
            Total:  total,
            Limit:  options.Limit,
            Offset: options.Offset,
        },
    )
}

/* reportServiceSweepFailures carries the sweep's failures on the envelope, so the command exits non-zero over them and can gate a deployment. */
func reportServiceSweepFailures(
    errorItems []containerServiceListItem,
    envelope *output.Envelope,
) {
    if 0 == len(errorItems) {
        return
    }

    failedNames := make([]string, 0, len(errorItems))
    for _, item := range errorItems {
        failedNames = append(failedNames, item.Name)
    }

    envelope.SetError(
        "debug.buildFailed",
        "services failed to build",
        output.ErrorConfig{
            Details: map[string]any{
                "failedCount": len(errorItems),
                "failedNames": failedNames,
            },
            Cause: output.NewErrorCause(
                errorItems[0].ErrorString,
                map[string]any{
                    "serviceName": errorItems[0].Name,
                    "causeChain":  errorItems[0].ErrorCauseChain,
                },
            ),
        },
    )
}

/* resolveServiceForLifetime resolves through the owner of the registration: the container, or the run's scope for a scoped one. */
func resolveServiceForLifetime(
    ctx context.Context,
    serviceContainer containercontract.Container,
    runScope containercontract.Scope,
    serviceName string,
    lifetime string,
) (any, error) {
    if containercontract.ServiceLifetimeScoped == lifetime && false == exception.IsNil(runScope) {
        return runScope.Get(ctx, serviceName)
    }

    return serviceContainer.Get(ctx, serviceName)
}

/* errorContextCycleMarker stands in for a container the walk meets on its own path. */
const errorContextCycleMarker = "<cycle>"

/* errorContextDepthMarker stands in for a subtree past maximumErrorContextDepth. */
const errorContextDepthMarker = "<depth limit>"

/* errorContextMarshalFailureMarker stands in for a self-rendering value whose rendering failed; none of it is shown. */
const errorContextMarshalFailureMarker = "<marshal failed>"

/* maximumErrorContextDepth bounds the descent, since a deep enough acyclic context would overflow the stack, a fatal error no recover reaches. It matches the bound internal/copy.go puts on the same walk. */
const maximumErrorContextDepth = 10000

/* errorContextVisitKey keys the containers on the current path only: the same map under two sibling keys is not a cycle. A slice is keyed on its backing pointer and length. */
type errorContextVisitKey struct {
    pointer uintptr
    length  uintptr
}

/* the plain shapes the walk descends into; a defined type over them is converted, which keeps the backing pointer and so the cycle keying */
var plainContextMapType = reflect.TypeOf(map[string]any(nil))
var plainContextSliceType = reflect.TypeOf([]any(nil))

/* sanitizeErrorContextValueTracked runs before json.Marshal sees the context, so it carries its own cycle guard over the containers on the current path. */
func sanitizeErrorContextValueTracked(value any, seen map[errorContextVisitKey]struct{}, depth int, keepNoiseKeys bool) any {
    if nil == value {
        return nil
    }

    if maximumErrorContextDepth <= depth {
        return errorContextDepthMarker
    }

    /* a map or slice type that renders itself is rendered through its own method and the result walked, since the conversion below strips that method */
    if rendered, isRendered := renderedThroughItsOwnJson(value); true == isRendered {
        value = rendered
    }

    mapValue, isMap := value.(map[string]any)
    if false == isMap {
        /* a defined type over map[string]any, such as exceptioncontract.Context, is converted so the cycle, depth and noise guards apply to it */
        reflectedValue := reflect.ValueOf(value)
        if reflect.Map == reflectedValue.Kind() && true == reflectedValue.Type().ConvertibleTo(plainContextMapType) {
            mapValue = reflectedValue.Convert(plainContextMapType).Interface().(map[string]any)
            isMap = true
        }
    }
    if true == isMap {
        key := errorContextVisitKey{pointer: reflect.ValueOf(mapValue).Pointer()}
        if _, visited := seen[key]; true == visited {
            return errorContextCycleMarker
        }
        seen[key] = struct{}{}
        defer delete(seen, key)

        return sanitizeErrorContextMap(mapValue, seen, depth, keepNoiseKeys)
    }

    sliceValue, isSlice := value.([]any)
    if false == isSlice {
        /* a defined type over []any is converted for the same reason */
        reflectedValue := reflect.ValueOf(value)
        if reflect.Slice == reflectedValue.Kind() && true == reflectedValue.Type().ConvertibleTo(plainContextSliceType) {
            sliceValue = reflectedValue.Convert(plainContextSliceType).Interface().([]any)
            isSlice = true
        }
    }
    if true == isSlice {
        pointer := reflect.ValueOf(sliceValue).Pointer()
        if 0 != pointer {
            key := errorContextVisitKey{pointer: pointer, length: uintptr(len(sliceValue)) + 1}
            if _, visited := seen[key]; true == visited {
                return errorContextCycleMarker
            }
            seen[key] = struct{}{}
            defer delete(seen, key)
        }

        return sanitizeErrorContextSlice(sliceValue, seen, depth, keepNoiseKeys)
    }

    return value
}

/* a failing or panicking method renders as the failure marker, never as the plain shape its method masks */
func renderedThroughItsOwnJson(value any) (rendered any, isRendered bool) {
    /* only the shapes the walk would otherwise convert; any other self-marshaling value reaches the encoder as it is */
    if kind := reflect.ValueOf(value).Kind(); reflect.Map != kind && reflect.Slice != kind {
        return nil, false
    }

    _, isMarshaler := value.(json.Marshaler)
    _, isTextMarshaler := value.(encoding.TextMarshaler)
    if false == isMarshaler && false == isTextMarshaler {
        return nil, false
    }

    defer func() {
        if nil != recover() {
            rendered = errorContextMarshalFailureMarker
            isRendered = true
        }
    }()

    encoded, marshalErr := json.Marshal(value)
    if nil != marshalErr {
        return errorContextMarshalFailureMarker, true
    }

    decoder := json.NewDecoder(bytes.NewReader(encoded))
    decoder.UseNumber()
    if decodeErr := decoder.Decode(&rendered); nil != decodeErr {
        return errorContextMarshalFailureMarker, true
    }

    return rendered, true
}

func sanitizeErrorContextMap(value map[string]any, seen map[errorContextVisitKey]struct{}, depth int, keepNoiseKeys bool) map[string]any {
    result := map[string]any{}

    for key, itemValue := range value {
        if false == keepNoiseKeys && true == shouldDropErrorContextKey(key) {
            continue
        }

        /* the rule of a free-text password pair, applied to a context key: its whole value is withheld */
        if nil != itemValue && true == strings.Contains(strings.ToLower(key), "password") {
            result[key] = internal.RedactedQueryValue

            continue
        }

        result[key] = sanitizeErrorContextValueTracked(itemValue, seen, depth+1, keepNoiseKeys)
    }

    return result
}

func sanitizeErrorContextSlice(value []any, seen map[errorContextVisitKey]struct{}, depth int, keepNoiseKeys bool) []any {
    result := make([]any, 0, len(value))

    for _, itemValue := range value {
        result = append(result, sanitizeErrorContextValueTracked(itemValue, seen, depth+1, keepNoiseKeys))
    }

    return result
}

/* shouldDropErrorContextKey names diagnostic noise, not secrets: stack and trace entries are dropped below full verbosity; a key holding password is withheld by the walk. */
func shouldDropErrorContextKey(key string) bool {
    lowerKey := strings.ToLower(key)

    return true == strings.Contains(lowerKey, "trace") || true == strings.Contains(lowerKey, "stack")
}

func truncateTableCellValue(value string) string {
    maxLength := 220

    if len(value) <= maxLength {
        return value
    }

    return value[:runeAwareByteLimit(value, maxLength-3)] + "..."
}

func runeAwareByteLimit(value string, limit int) int {
    if 0 >= limit {
        return 0
    }

    cut := 0

    for cut < len(value) {
        _, size := utf8.DecodeRuneInString(value[cut:])
        if 0 == size {
            break
        }
        if cut+size > limit {
            break
        }

        cut = cut + size
    }

    return cut
}

func truncateTableCellValueByVerbosity(value string, verbosityLevel int) string {
    if 3 <= verbosityLevel {
        return value
    }

    return truncateTableCellValue(value)
}

func buildContainerServiceTableRows(
    item containerServiceListItem,
    options output.Options,
) [][]string {
    typeValue := item.TypeName
    if "" != item.ErrorString {
        typeValue = "<error>"
    }

    if "" == item.ErrorString {
        return [][]string{
            {item.Name, typeValue, ""},
        }
    }

    errorLines := buildContainerServiceErrorLines(item, options.VerbosityLevel)

    rowCount := len(errorLines)
    if 1 > rowCount {
        rowCount = 1
        errorLines = []string{""}
    }

    rows := make([][]string, 0, rowCount)

    for index := 0; index < rowCount; index++ {
        nameCell := ""
        typeCell := ""

        if 0 == index {
            nameCell = item.Name
            typeCell = typeValue
        }

        rows = append(
            rows,
            []string{nameCell, typeCell, errorLines[index]},
        )
    }

    return rows
}

/* buildContainerServiceErrorLines renders one failed service's error cell: the verbosity ladder cuts the message and the context json, never the causes. */
func buildContainerServiceErrorLines(item containerServiceListItem, verbosityLevel int) []string {
    messageLines := []string{}
    if "" != item.ErrorString {
        messageLines = splitLines(item.ErrorString)
    }

    causeLines := make([]string, 0, len(item.ErrorCauseChain))
    for _, causeEntry := range item.ErrorCauseChain {
        causeLines = append(causeLines, splitLines("caused by: "+causeEntry)...)
    }

    contextLines := []string{}
    if "" != item.ErrorContextJson {
        contextLines = wrapFixedWidth(item.ErrorContextJson, 80)
    }

    lines := limitErrorLinesByVerbosity(messageLines, causeLines, contextLines, verbosityLevel)

    if 0 == len(lines) {
        return []string{""}
    }

    return lines
}

/* limitErrorLinesByVerbosity applies the ladder to the message and the context as one budget and splices the cause lines whole between them; the cut marker stays on the last rendered line. */
func limitErrorLinesByVerbosity(messageLines []string, causeLines []string, contextLines []string, verbosityLevel int) []string {
    budgeted := make([]string, 0, len(messageLines)+len(contextLines))
    budgeted = append(budgeted, messageLines...)
    budgeted = append(budgeted, contextLines...)

    limited := limitLinesByVerbosity(budgeted, verbosityLevel)
    cut := len(limited) < len(budgeted)
    if true == cut && 0 < len(limited) {
        limited[len(limited)-1] = strings.TrimSuffix(limited[len(limited)-1], verbosityCutMarker)
    }

    messageShown := len(messageLines)
    if messageShown > len(limited) {
        messageShown = len(limited)
    }

    lines := make([]string, 0, len(limited)+len(causeLines))
    lines = append(lines, limited[:messageShown]...)
    lines = append(lines, causeLines...)
    lines = append(lines, limited[messageShown:]...)

    if true == cut && 0 < len(lines) {
        lines[len(lines)-1] = lines[len(lines)-1] + verbosityCutMarker
    }

    return lines
}

func wrapFixedWidth(value string, width int) []string {
    if "" == value {
        return []string{""}
    }
    if 1 >= width {
        return []string{value}
    }

    result := make([]string, 0, (len(value)/width)+1)

    for 0 < len(value) {
        if len(value) <= width {
            result = append(result, value)
            break
        }

        cut := runeAwareByteLimit(value, width)
        if 0 == cut {
            /* a rune wider than the wrap width is kept whole */
            _, size := utf8.DecodeRuneInString(value)
            cut = size
        }

        result = append(result, value[:cut])
        value = value[cut:]
    }

    return result
}

func splitLines(value string) []string {
    if "" == value {
        return []string{""}
    }

    normalized := strings.ReplaceAll(value, "\r\n", "\n")
    normalized = strings.ReplaceAll(normalized, "\r", "\n")

    lines := strings.Split(normalized, "\n")
    if 0 == len(lines) {
        return []string{""}
    }

    return lines
}

func limitLinesByVerbosity(lines []string, verbosityLevel int) []string {
    maxLines := errorMaxLinesForVerbosityLevel(verbosityLevel)
    if 0 == maxLines {
        return lines
    }

    if len(lines) <= maxLines {
        return lines
    }

    limited := make([]string, 0, maxLines)
    for index := 0; index < maxLines; index++ {
        limited = append(limited, lines[index])
    }

    if 0 < len(limited) {
        limited[len(limited)-1] = limited[len(limited)-1] + verbosityCutMarker
    }

    return limited
}

/* verbosityCutMarker is the suffix of a line the ladder left lines out below. */
const verbosityCutMarker = " ..."

func errorMaxLinesForVerbosityLevel(verbosityLevel int) int {
    if 3 <= verbosityLevel {
        return 0
    }
    if 2 == verbosityLevel {
        return 4
    }
    if 1 == verbosityLevel {
        return 2
    }

    return 1
}

func (instance *ContainerCommand) populateSingleService(
    ctx context.Context,
    serviceContainer containercontract.Container,
    runScope containercontract.Scope,
    serviceName string,
    options output.Options,
    envelope *output.Envelope,
) {
    /* a name a scoped registration answers to resolves as scoped, even where a container service shares it */
    lifetime := containercontract.ServiceLifetimeContainer
    if reporter, isReporter := serviceContainer.(serviceDescriptionReporter); true == isReporter {
        for _, description := range reporter.ServiceDescriptions() {
            if serviceName == description.Name && containercontract.ServiceLifetimeScoped == description.Lifetime {
                lifetime = containercontract.ServiceLifetimeScoped
            }
        }
    }

    isScoped := containercontract.ServiceLifetimeScoped == lifetime

    serviceInstance, getErr := resolveServiceForLifetime(ctx, serviceContainer, runScope, serviceName, lifetime)

    typeName := ""
    errorString := ""
    errorContextJson := emptyErrorContextJsonForFormat(options)
    errorCauseChain := []string{}

    notBuiltReason := sweepNotBuiltReason(getErr, lifetime)
    if "" != notBuiltReason {
        getErr = nil
    }

    if nil != getErr {
        errorString = providerErrorText(getErr)
        errorCauseChain = redactedCauseChain(normalizeErrorCauseChain(resolveErrorCauseChain(getErr)))
        errorContextJson = resolveErrorContextJson(getErr, options)

        /* a registered service that fails to build is a wiring error, not notFound; a registration of either lifetime counts as present */
        errorCode := "debug.buildFailed"
        errorMessage := "service failed to build"

        if false == serviceContainer.Has(serviceName) && false == isScoped {
            errorCode = "debug.notFound"
            errorMessage = "service not found"
        }

        causeDetails := (map[string]any)(nil)
        if 0 < len(errorCauseChain) {
            causeDetails = map[string]any{
                "causeChain": errorCauseChain,
            }
        }

        envelope.SetError(
            errorCode,
            errorMessage,
            output.ErrorConfig{
                Details: map[string]any{
                    "serviceName": serviceName,
                },
                Cause: output.NewErrorCause(
                    errorString,
                    causeDetails,
                ),
            },
        )
    }

    if nil != serviceInstance {
        typeName = fmt.Sprintf("%T", serviceInstance)
    }

    view := newTeardownView(serviceContainer)

    details := containerServiceDetails{
        Name:             serviceName,
        Lifetime:         lifetime,
        TypeName:         typeName,
        ErrorString:      errorString,
        ErrorCauseChain:  errorCauseChain,
        ErrorContextJson: errorContextJson,
        NotBuilt:         notBuiltReason,
        Teardown:         view.forService(serviceName, lifetime),
    }

    if output.FormatTable == options.Format {
        builder := output.NewTableBuilder()
        builder.AddSummaryLine(
            fmt.Sprintf(
                "SERVICE: %s",
                serviceName,
            ),
        )

        block := builder.AddBlock(
            "DETAILS",
            []string{"key", "value"},
        )

        block.AddRow([]string{"name", details.Name})
        block.AddRow([]string{"lifetime", details.Lifetime})
        block.AddRow([]string{"type", details.TypeName})

        statusValue := "ok"
        if "" != details.ErrorString {
            statusValue = "error"
        } else if "" != details.NotBuilt {
            statusValue = details.NotBuilt
        }
        block.AddRow([]string{"status", statusValue})

        if "" != details.ErrorString {
            block.AddRow([]string{"error", details.ErrorString})

            for _, causeEntry := range details.ErrorCauseChain {
                block.AddRow([]string{"caused by", causeEntry})
            }

            block.AddRow([]string{"errorContextJson", details.ErrorContextJson})
        }

        /* windowed on this service only where the plan can list it */
        shownNames := map[string]struct{}{}
        if false == isScoped {
            shownNames[serviceName] = struct{}{}
        }

        view.addBlock(builder, shownNames)

        envelope.Table = builder.Build()

        return
    }

    envelope.Data = details
}

var _ clicontract.Command = (*ContainerCommand)(nil)

/* sweepNotBuiltReason answers why a scoped registration the run cannot build is no failure, a phase service of another phase or one the run did not install, and empty otherwise */
func sweepNotBuiltReason(getErr error, lifetime string) string {
    if nil == getErr || containercontract.ServiceLifetimeScoped != lifetime {
        return ""
    }

    if true == exception.ChainIs(getErr, containercontract.ErrRuntimeKindRefused) {
        return ContainerSweepNotBuiltNeedsRequest
    }

    if true == exception.ChainIs(getErr, container.ErrPhaseServiceNotInstalled) {
        return ContainerSweepNotBuiltPhaseValueNotInstalled
    }

    return ""
}
