package openapi

import (
    "reflect"
    "regexp"
    "sort"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/openapiseam"
)

/* schemaDirection tells the schema of what the server writes from the schema of what it reads: encoding/json honours ",string" on every decoded scalar, and on a written one only where no codec writes it */
type schemaDirection int

const (
    directionResponse schemaDirection = iota
    directionRequest
)

type schemaKey struct {
    schemaType reflect.Type
    direction  schemaDirection
}

type schemaBuilder struct {
    components map[string]*Schema
    names      map[schemaKey]string
    differing  map[reflect.Type]bool
    direction  schemaDirection
    /* visited holds the structs being built of one direction, since a root is built in one */
    visited    map[reflect.Type]bool
    unreadable *[]unreadableStringOption
}

func newSchemaBuilder(names map[schemaKey]string, differing map[reflect.Type]bool) *schemaBuilder {
    return &schemaBuilder{
        components: make(map[string]*Schema),
        names:      names,
        differing:  differing,
        direction:  directionResponse,
        visited:    make(map[reflect.Type]bool),
        unreadable: &[]unreadableStringOption{},
    }
}

/* inDirection answers a builder of the direction over the same components and names */
func (instance *schemaBuilder) inDirection(direction schemaDirection) *schemaBuilder {
    builder := *instance
    builder.direction = direction
    builder.visited = make(map[reflect.Type]bool)

    return &builder
}

type unreadableStringOption struct {
    route     string
    owner     reflect.Type
    fieldName string
}

func (instance *schemaBuilder) noteUnreadableStringOption(candidate embeddedCandidate) {
    for _, noted := range *instance.unreadable {
        if candidate.owner == noted.owner && candidate.field.Name == noted.fieldName {
            return
        }
    }

    *instance.unreadable = append(*instance.unreadable, unreadableStringOption{owner: candidate.owner, fieldName: candidate.field.Name})
}

/* schemaPlan is what the document's schemas are built from, decided before the first one is */
type schemaPlan struct {
    requestTypes []reflect.Type
    names        map[schemaKey]string
    differing    map[reflect.Type]bool
    unreadable   []unreadableStringOption
}

func (instance *schemaPlan) newBuilder() *schemaBuilder {
    return newSchemaBuilder(instance.names, instance.differing)
}

/* publishedOperation holds the types one operation of the document describes, in the order the generator visits them */
type publishedOperation struct {
    route         string
    requestType   reflect.Type
    responseTypes []reflect.Type
}

/* planSchemas walks every published type in both directions under the names of the response forms, so the types whose forms differ are read from the schemas themselves, and then names the request forms */
func planSchemas(routeDefinitions []httpcontract.RouteDefinition, registry *Registry, slotOwners map[string]slotOwner) (*schemaPlan, *exception.Error) {
    requestTypes := make([]reflect.Type, len(routeDefinitions))
    for routeIndex, routeDefinition := range routeDefinitions {
        descriptor, _ := describedRoute(routeDefinition, registry)

        requestType, refusal := resolveRequestType(routeDefinition, descriptor)
        if nil != refusal {
            return nil, refusal
        }

        requestTypes[routeIndex] = requestType
    }

    responseForms := newSchemaBuilder(make(map[schemaKey]string), nil)
    requestForms := newSchemaBuilder(make(map[schemaKey]string), nil)
    inRequests := make(map[string]bool)
    inResponses := make(map[string]bool)

    for _, operation := range publishedOperationsOf(routeDefinitions, registry, requestTypes, slotOwners) {
        notedBefore := len(*responseForms.unreadable)

        if nil != operation.requestType {
            collectReferences(responseForms.inDirection(directionResponse).rootSchema(operation.requestType), inRequests)
            requestForms.inDirection(directionRequest).rootSchema(operation.requestType)
        }

        for _, responseType := range operation.responseTypes {
            collectReferences(responseForms.inDirection(directionResponse).rootSchema(responseType), inResponses)
            requestForms.inDirection(directionRequest).rootSchema(responseType)
        }

        for index := notedBefore; index < len(*responseForms.unreadable); index++ {
            (*responseForms.unreadable)[index].route = operation.route
        }
    }

    referencesByName := make(map[string]map[string]bool, len(responseForms.components))
    for name, component := range responseForms.components {
        references := make(map[string]bool)
        collectReferences(component, references)
        referencesByName[name] = references
    }

    followReferences(inRequests, referencesByName)
    followReferences(inResponses, referencesByName)

    differingNames := differingComponentNames(responseForms.components, requestForms.components, referencesByName)
    differing := make(map[reflect.Type]bool, len(differingNames))
    for key, name := range responseForms.names {
        if true == differingNames[name] {
            differing[key.schemaType] = true
        }
    }

    plan := &schemaPlan{
        requestTypes: requestTypes,
        names:        responseForms.names,
        differing:    differing,
        unreadable:   *responseForms.unreadable,
    }

    if refusal := plan.nameRequestForms(routeDefinitions, registry, inRequests, inResponses); nil != refusal {
        return nil, refusal
    }

    return plan, nil
}

func publishedOperationsOf(
    routeDefinitions []httpcontract.RouteDefinition,
    registry *Registry,
    requestTypes []reflect.Type,
    slotOwners map[string]slotOwner,
) []publishedOperation {
    var operations []publishedOperation

    for routeIndex, routeDefinition := range routeDefinitions {
        descriptor, _ := describedRoute(routeDefinition, registry)

        route := routeDefinition.Name()
        if "" == route {
            route = routeDefinition.Pattern()
        }

        var responseTypes []reflect.Type
        for _, response := range sortedResponses(descriptor) {
            responseTypes = append(responseTypes, response.Type)
        }

        for expansionIndex, expansion := range expandOptionalTailSegment(routeDefinition.Pattern(), routeDefinition.Requirements()) {
            path, _ := convertPattern(expansion.pattern)

            for _, method := range routeMethods(routeDefinition) {
                owner, owned := slotOwners[path+" "+strings.ToUpper(method)]
                if false == owned || routeIndex != owner.routeIndex || expansionIndex != owner.expansionIndex {
                    continue
                }

                operation := publishedOperation{route: route, responseTypes: responseTypes}
                if true == methodAcceptsRequestBody(method) {
                    operation.requestType = requestTypes[routeIndex]
                }

                operations = append(operations, operation)
            }
        }
    }

    return operations
}

const componentReferencePrefix = "#/components/schemas/"

/* collectReferences adds the components a schema names, without following them */
func collectReferences(schema *Schema, references map[string]bool) {
    if nil == schema {
        return
    }

    if "" != schema.Reference {
        references[strings.TrimPrefix(schema.Reference, componentReferencePrefix)] = true
    }

    for _, member := range schema.AllOf {
        collectReferences(member, references)
    }

    for _, property := range schema.Properties {
        collectReferences(property, references)
    }

    collectReferences(schema.Items, references)
    collectReferences(schema.AdditionalProperties, references)
}

/* followReferences grows the names to every component they lead to */
func followReferences(names map[string]bool, referencesByName map[string]map[string]bool) {
    var queue []string
    for name := range names {
        queue = append(queue, name)
    }

    for 0 < len(queue) {
        name := queue[0]
        queue = queue[1:]

        for reference := range referencesByName[name] {
            if false == names[reference] {
                names[reference] = true
                queue = append(queue, reference)
            }
        }
    }
}

/* differingComponentNames answers the components whose two forms differ, themselves or through a component they lead to */
func differingComponentNames(responseForms map[string]*Schema, requestForms map[string]*Schema, referencesByName map[string]map[string]bool) map[string]bool {
    referrersByName := make(map[string]map[string]bool, len(referencesByName))
    for name, references := range referencesByName {
        for reference := range references {
            if nil == referrersByName[reference] {
                referrersByName[reference] = make(map[string]bool)
            }
            referrersByName[reference][name] = true
        }
    }

    differing := make(map[string]bool)
    for name, responseForm := range responseForms {
        if false == reflect.DeepEqual(responseForm, requestForms[name]) {
            differing[name] = true
        }
    }

    followReferences(differing, referrersByName)

    return differing
}

const requestComponentSuffix = "Request"

var requestSchemaNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

/* chosenRequestName is a RequestSchemaName with the route that gave it */
type chosenRequestName struct {
    name        string
    routeName   string
    requestType reflect.Type
}

func chosenInRouteOrder(chosenByType map[reflect.Type]chosenRequestName) []chosenRequestName {
    ordered := make([]chosenRequestName, 0, len(chosenByType))
    for _, chosen := range chosenByType {
        ordered = append(ordered, chosen)
    }

    sort.Slice(ordered, func(left int, right int) bool {
        return ordered[left].routeName < ordered[right].routeName
    })

    return ordered
}

/* heldNames answers the names no chosen name may take: every component's own but that of a type of requests alone given another name. Types sharing a bare name are numbered in the order the routes are visited, so each holds every number any of them could get and releases none. */
func (instance *schemaPlan) heldNames(
    componentNames []string,
    typeByName map[string]reflect.Type,
    chosenByType map[reflect.Type]chosenRequestName,
    inResponses map[string]bool,
) map[string]reflect.Type {
    typesByBareName := make(map[string][]reflect.Type)
    typeCountByStem := make(map[string]int)
    for _, name := range componentNames {
        schemaType := typeByName[name]
        bareName := sanitizeComponentName(schemaType.Name())
        typesByBareName[bareName] = append(typesByBareName[bareName], schemaType)
        typeCountByStem[bareNameStem(bareName)]++
    }

    /* a number given to one type can move a type whose name ends in that number, so the types of one stem are judged together */
    sharedStems := make(map[string]bool)
    for bareName, types := range typesByBareName {
        if 1 < len(types) {
            sharedStems[bareNameStem(bareName)] = true
        }
    }

    bareNames := make([]string, 0, len(typesByBareName))
    for bareName := range typesByBareName {
        bareNames = append(bareNames, bareName)
    }
    sort.Strings(bareNames)

    held := make(map[string]reflect.Type, len(componentNames))
    for _, bareName := range bareNames {
        types := typesByBareName[bareName]
        stem := bareNameStem(bareName)
        if false == sharedStems[stem] {
            _, isChosen := chosenByType[types[0]]
            if true == inResponses[bareName] || false == instance.differing[types[0]] || false == isChosen {
                held[bareName] = types[0]
            }

            continue
        }

        sort.Slice(types, func(left int, right int) bool {
            return types[left].PkgPath()+types[left].String() < types[right].PkgPath()+types[right].String()
        })

        held[bareName] = types[0]
        for number := 2; number <= typeCountByStem[stem]; number++ {
            numbered := bareName + strconv.Itoa(number)
            if _, isHeld := held[numbered]; false == isHeld {
                held[numbered] = types[0]
            }
        }
    }

    return held
}

func bareNameStem(bareName string) string {
    return strings.TrimRight(bareName, "0123456789")
}

/* nameRequestForms gives every differing request form its name: the chosen one, the type's own where no response describes it, or the type's name plus the suffix */
func (instance *schemaPlan) nameRequestForms(
    routeDefinitions []httpcontract.RouteDefinition,
    registry *Registry,
    inRequests map[string]bool,
    inResponses map[string]bool,
) *exception.Error {
    chosenByType, refusal := instance.chosenRequestNames(routeDefinitions, registry, inRequests)
    if nil != refusal {
        return refusal
    }

    typeByName := make(map[string]reflect.Type, len(instance.names))
    componentNames := make([]string, 0, len(instance.names))
    for key, name := range instance.names {
        typeByName[name] = key.schemaType
        componentNames = append(componentNames, name)
    }
    sort.Strings(componentNames)

    holders := instance.heldNames(componentNames, typeByName, chosenByType, inResponses)

    for _, chosen := range chosenInRouteOrder(chosenByType) {
        if holder, held := holders[chosen.name]; true == held {
            return refuseRequestSchemaName(
                "the request schema name of an openapi descriptor already names another component",
                chosen,
                chosen.requestType,
                map[string]any{"componentType": holder.String()},
            )
        }
    }

    for schemaType, chosen := range chosenByType {
        holders[chosen.name] = schemaType
        instance.names[schemaKey{schemaType: schemaType, direction: directionRequest}] = chosen.name
    }

    for _, name := range componentNames {
        schemaType := typeByName[name]
        key := schemaKey{schemaType: schemaType, direction: directionRequest}
        if _, isNamed := instance.names[key]; true == isNamed || false == inRequests[name] || false == instance.differing[schemaType] {
            continue
        }

        if false == inResponses[name] {
            instance.names[key] = name

            continue
        }

        requestName := numberedComponentName(name+requestComponentSuffix, func(candidate string) bool {
            _, held := holders[candidate]

            return held
        })

        holders[requestName] = schemaType
        instance.names[key] = requestName
    }

    return nil
}

/* chosenRequestNames reads the names in the order of the route names, so the order the routes are registered in decides neither a chosen name nor its refusal */
func (instance *schemaPlan) chosenRequestNames(
    routeDefinitions []httpcontract.RouteDefinition,
    registry *Registry,
    inRequests map[string]bool,
) (map[reflect.Type]chosenRequestName, *exception.Error) {
    if nil == registry {
        return nil, nil
    }

    requestTypeByRoute := make(map[string]reflect.Type, len(routeDefinitions))
    for routeIndex, routeDefinition := range routeDefinitions {
        if nil == requestTypeByRoute[routeDefinition.Name()] {
            requestTypeByRoute[routeDefinition.Name()] = instance.requestTypes[routeIndex]
        }
    }

    chosenByType := make(map[reflect.Type]chosenRequestName)
    typeByChosenName := make(map[string]reflect.Type)

    for _, routeName := range registry.describedRouteNames() {
        chosen := chosenRequestName{name: registry.descriptorsByRoute[routeName].RequestSchemaName, routeName: routeName}
        if "" == chosen.name {
            continue
        }

        requestType := requestTypeByRoute[routeName]
        if nil != requestType {
            requestType = dereferencedType(requestType)
            chosen.requestType = requestType
        }

        if false == requestSchemaNamePattern.MatchString(chosen.name) {
            return nil, refuseRequestSchemaName("the request schema name of an openapi descriptor holds a character no component key admits", chosen, requestType, nil)
        }

        componentName, hasComponent := instance.names[schemaKey{schemaType: requestType, direction: directionResponse}]
        if false == hasComponent || false == inRequests[componentName] {
            return nil, refuseRequestSchemaName("an openapi descriptor names the request schema of a request with no component of its own", chosen, requestType, nil)
        }

        if false == instance.differing[requestType] {
            return nil, refuseRequestSchemaName("an openapi descriptor names the request schema of a type whose request and response forms are the same", chosen, requestType, nil)
        }

        if earlier, isNamed := chosenByType[requestType]; true == isNamed {
            if earlier.name == chosen.name {
                continue
            }

            return nil, refuseRequestSchemaName(
                "two openapi descriptors give one request type different schema names",
                chosen,
                requestType,
                map[string]any{"otherRouteName": earlier.routeName, "otherRequestSchemaName": earlier.name},
            )
        }

        if otherType, isTaken := typeByChosenName[chosen.name]; true == isTaken {
            return nil, refuseRequestSchemaName(
                "two openapi descriptors give one schema name to different request types",
                chosen,
                requestType,
                map[string]any{"otherRouteName": chosenByType[otherType].routeName, "otherRequestType": otherType.String()},
            )
        }

        chosenByType[requestType] = chosen
        typeByChosenName[chosen.name] = requestType
    }

    return chosenByType, nil
}

func refuseRequestSchemaName(message string, chosen chosenRequestName, requestType reflect.Type, details map[string]any) *exception.Error {
    context := map[string]any{
        "routeName":         chosen.routeName,
        "requestSchemaName": chosen.name,
        "requestType":       "",
    }
    if nil != requestType {
        context["requestType"] = requestType.String()
    }
    for key, value := range details {
        context[key] = value
    }

    return exception.NewError(message, context, nil)
}

func init() {
    openapiseam.InstallUnreadableStringOptionFinder(findUnreadableStringOptions)
}

/* findUnreadableStringOptions answers nothing for routes VerifyDescriptors refuses */
func findUnreadableStringOptions(routeDefinitions []httpcontract.RouteDefinition, registry any) []openapiseam.UnreadableStringOption {
    openApiRegistry, isRegistry := registry.(*Registry)
    if false == isRegistry {
        return nil
    }

    plan, refusal := planSchemas(routeDefinitions, openApiRegistry, slotOwnersOf(routeDefinitions))
    if nil != refusal {
        return nil
    }

    options := make([]openapiseam.UnreadableStringOption, 0, len(plan.unreadable))
    for _, unreadable := range plan.unreadable {
        options = append(options, openapiseam.UnreadableStringOption{
            Route:     unreadable.route,
            TypeName:  unreadable.owner.String(),
            FieldName: unreadable.fieldName,
        })
    }

    return options
}
