package main

import (
    "encoding/json"
    "net/http"
    "sort"
    "strings"
)

const openApiLabel = "openapi served"

const openApiRoute = "/openapi.json"

const openApiExpectedTitle = "Melody Example API"

/* the one operation described with a typed response, so it proves both the router and the registry */
const openApiValidatedPath = "/products/api/create"

type openApiPin struct {
    path      string
    method    string
    operation string
    schema    string

    describedOperationCount int
}

func openApiPinFor(target supervisedExample) openApiPin {
    if true == target.catalogueTranslated {
        return openApiPin{path: "/categories/api/update/{id}", method: "put", operation: "example.categories.api.update", schema: "ApiResponse_category.CategoryResponse", describedOperationCount: 20}
    }

    return openApiPin{path: "/{_locale}/i18n/greeting", method: "get", operation: "example.i18n.greeting", schema: "GreetingResponse", describedOperationCount: 4}
}

func runOpenApiCheck(target supervisedExample) {
    baseUrl := target.baseUrl

    client := newLiveExampleClient(baseUrl)

    /* the fourth major's document lists every path, internal and admin ones among them, so it is the admin's alone */
    if 4 <= target.major {
        anonymous := client.call(openApiLabel, liveExampleRequest{method: "GET", path: openApiRoute, headerList: map[string]string{"Accept": "application/json"}})
        requireLiveExampleStatus(openApiLabel, openApiRoute, anonymous, http.StatusUnauthorized)
        pass("%s refuses an anonymous caller with 401", openApiRoute)

        client = newSignedInLiveExampleClient(target, exampleHttpAdminUsername, exampleHttpAdminPassword)
    }

    response := client.get(openApiLabel, openApiRoute)
    requireLiveExampleStatus(openApiLabel, openApiRoute, response, http.StatusOK)

    document := map[string]any{}
    if decodeErr := json.Unmarshal(response.body, &document); nil != decodeErr {
        fail(
            "%s: %s answered 200 with a body that is not json (%v): %s",
            openApiLabel,
            openApiRoute,
            decodeErr,
            exampleTruncate(response.bodyText()),
        )
    }
    pass("%s decoded as json over live http", openApiRoute)

    assertOpenApiInfo(document)
    assertOpenApiBootedRoutes(document, openApiPinFor(target))
    assertOpenApiReferencesResolve(document)
    assertOpenApiRequestSchemaCarriesTheValidateConstraints(document, target)

    if true == target.catalogueTranslated {
        assertOpenApiPictureUploadCarriesItsMultipartBody(document)
        assertOpenApiDescribesTheEnvelopeRefusalsAndSecurity(document, openApiPinFor(target))
    }
}

/* the fourth major describes the envelope its doors answer, their refusals and the schemes a caller presents */
func assertOpenApiDescribesTheEnvelopeRefusalsAndSecurity(document map[string]any, pin openApiPin) {
    components, _ := document["components"].(map[string]any)
    schemas, _ := components["schemas"].(map[string]any)
    envelope, _ := schemas[pin.schema].(map[string]any)
    properties, _ := envelope["properties"].(map[string]any)
    for _, property := range []string{"success", "payload", "errors"} {
        if nil == properties[property] {
            fail("%s: %s describes no %q, so it is not the envelope the doors answer (%v)", openApiLabel, pin.schema, property, properties)
        }
    }
    pass("the %s component is the {success,payload,errors} envelope the doors answer", pin.schema)

    securitySchemes, _ := components["securitySchemes"].(map[string]any)
    csrf, _ := securitySchemes["csrf"].(map[string]any)
    if 6 != len(securitySchemes) || "X-CSRF-Token" != csrf["name"] || nil == securitySchemes["metricsBearer"] {
        fail("%s: the document describes the security schemes %v, wanted session, csrf, jwt, deviceToken, internalSignature and metricsBearer", openApiLabel, openApiSortedKeys(securitySchemes))
    }

    paths, _ := document["paths"].(map[string]any)
    pathItem, _ := paths[pin.path].(map[string]any)
    operation, _ := pathItem[pin.method].(map[string]any)
    responses, _ := operation["responses"].(map[string]any)
    security, _ := operation["security"].([]any)
    for _, status := range []string{"400", "401", "403", "404"} {
        if nil == responses[status] {
            fail("%s: %s %s describes no %s refusal (%v)", openApiLabel, pin.method, pin.path, status, openApiSortedKeys(responses))
        }
    }
    requirement := map[string]any{}
    if 1 == len(security) {
        requirement, _ = security[0].(map[string]any)
    }
    if 2 != len(requirement) || nil == requirement["session"] || nil == requirement["csrf"] {
        fail("%s: %s %s does not require the session with the csrf token, the one requirement it names being %v", openApiLabel, pin.method, pin.path, operation["security"])
    }
    pass("%s %s describes its 4xx refusals and requires the session with the csrf token; %d security schemes published", pin.method, pin.path, len(securitySchemes))
}

/* the fourth major's picture upload takes a multipart part, which its descriptor publishes since no type derives it */
func assertOpenApiPictureUploadCarriesItsMultipartBody(document map[string]any) {
    paths, _ := document["paths"].(map[string]any)
    pathItem, _ := paths["/products/api/picture/{id}"].(map[string]any)
    operation, _ := pathItem["post"].(map[string]any)
    requestBody, _ := operation["requestBody"].(map[string]any)
    content, _ := requestBody["content"].(map[string]any)
    mediaType, _ := content["multipart/form-data"].(map[string]any)
    schema, _ := mediaType["schema"].(map[string]any)
    properties, _ := schema["properties"].(map[string]any)
    picture, _ := properties["picture"].(map[string]any)
    if true != requestBody["required"] || "binary" != picture["format"] {
        fail("%s: post /products/api/picture/{id} publishes no multipart body with a binary picture part (%v)", openApiLabel, requestBody)
    }
    pass("post /products/api/picture/{id} publishes its required multipart/form-data body with the binary picture part")
}

func assertOpenApiInfo(document map[string]any) {
    info, isMap := document["info"].(map[string]any)
    if false == isMap {
        fail("%s: the document carries no info object", openApiLabel)
    }

    title, isString := info["title"].(string)
    if false == isString {
        fail("%s: info.title is missing or not a string", openApiLabel)
    }
    if openApiExpectedTitle != title {
        fail(
            "%s: info.title is %q, wanted %q — the served document was not built from the example's own Info",
            openApiLabel,
            title,
            openApiExpectedTitle,
        )
    }
    pass("the served document carries the example's own info.title (%q)", title)
}

func assertOpenApiBootedRoutes(document map[string]any, pin openApiPin) {
    paths, isMap := document["paths"].(map[string]any)
    if false == isMap {
        fail("%s: the document carries no paths object", openApiLabel)
    }

    if pin.describedOperationCount >= len(paths) {
        fail(
            "%s: the document holds %d path(s), which is at or below the %d operation(s) config/openapi.go describes by hand — it was generated from an empty router, so nothing here reflects the booted route table",
            openApiLabel,
            len(paths),
            pin.describedOperationCount,
        )
    }
    pass("the document holds %d paths, more than the %d hand-described operations (it saw the booted router)", len(paths), pin.describedOperationCount)

    pathItem, pathExists := paths[pin.path].(map[string]any)
    if false == pathExists {
        fail(
            "%s: the document has no %q path — the booted route table holds it, so the generator dropped it (paths present: %s)",
            openApiLabel,
            pin.path,
            strings.Join(openApiSortedKeys(paths), ", "),
        )
    }

    operation, operationExists := pathItem[pin.method].(map[string]any)
    if false == operationExists {
        fail("%s: %q carries no %q operation", openApiLabel, pin.path, pin.method)
    }

    operationId, isString := operation["operationId"].(string)
    if false == isString || pin.operation != operationId {
        fail(
            "%s: %s %s reports operationId %q, wanted the route name %q",
            openApiLabel,
            pin.method,
            pin.path,
            operationId,
            pin.operation,
        )
    }
    pass("%s %s carries the booted route's own name as its operationId (%s)", pin.method, pin.path, operationId)

    reference := openApiResponseSchemaReference(operation)
    if "" == reference {
        fail(
            "%s: the 200 response of %s %s references no component schema — the handler produced a document without the registry's descriptors, so every described response degraded to the bare \"default\" one",
            openApiLabel,
            pin.method,
            pin.path,
        )
    }
    if false == strings.HasSuffix(reference, "/"+pin.schema) {
        fail(
            "%s: the 200 response of %s %s references %q, wanted the %s component",
            openApiLabel,
            pin.method,
            pin.path,
            reference,
            pin.schema,
        )
    }
    pass("the 200 response of %s %s references the %s component schema", pin.method, pin.path, pin.schema)
}

func openApiResponseSchemaReference(operation map[string]any) string {
    responses, isMap := operation["responses"].(map[string]any)
    if false == isMap {
        return ""
    }

    response, exists := responses["200"].(map[string]any)
    if false == exists {
        return ""
    }

    content, hasContent := response["content"].(map[string]any)
    if false == hasContent {
        return ""
    }

    mediaType, hasMediaType := content["application/json"].(map[string]any)
    if false == hasMediaType {
        return ""
    }

    schema, hasSchema := mediaType["schema"].(map[string]any)
    if false == hasSchema {
        return ""
    }

    reference, isString := schema["$ref"].(string)
    if false == isString {
        return ""
    }

    return reference
}

func assertOpenApiReferencesResolve(document map[string]any) {
    referenceList := []string{}
    openApiCollectReferences(document, &referenceList)

    if 0 == len(referenceList) {
        fail(
            "%s: the document holds no $ref at all — the pinned operation was asserted to carry one, so the walk itself is broken",
            openApiLabel,
        )
    }

    for _, reference := range referenceList {
        if false == openApiResolves(document, reference) {
            fail(
                "%s: the document references %q, which resolves to nothing inside it — every client generator that reads this document breaks on it",
                openApiLabel,
                reference,
            )
        }
    }

    pass("all %d $ref(s) in the served document resolve inside it", len(referenceList))
}

func openApiCollectReferences(node any, into *[]string) {
    switch typed := node.(type) {
    case map[string]any:
        for key, value := range typed {
            if "$ref" == key {
                if reference, isString := value.(string); true == isString {
                    *into = append(*into, reference)
                }

                continue
            }

            openApiCollectReferences(value, into)
        }
    case []any:
        for _, entry := range typed {
            openApiCollectReferences(entry, into)
        }
    }
}

/* an external reference is a generator defect: the example publishes one self-contained document */
func openApiResolves(document map[string]any, reference string) bool {
    if false == strings.HasPrefix(reference, "#/") {
        return false
    }

    var current any = document

    for _, rawSegment := range strings.Split(strings.TrimPrefix(reference, "#/"), "/") {
        segment := openApiUnescapePointerSegment(rawSegment)

        node, isMap := current.(map[string]any)
        if false == isMap {
            return false
        }

        value, exists := node[segment]
        if false == exists {
            return false
        }

        current = value
    }

    return true
}

func openApiUnescapePointerSegment(segment string) string {
    return strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
}

func openApiSortedKeys(node map[string]any) []string {
    keys := make([]string, 0, len(node))
    for key := range node {
        keys = append(keys, key)
    }

    sort.Strings(keys)

    return keys
}

/* reached through the operation's reference: two request types share the name CreateRequest and the generator suffixes the second */
func assertOpenApiRequestSchemaCarriesTheValidateConstraints(document map[string]any, target supervisedExample) {
    paths, _ := document["paths"].(map[string]any)
    pathItem, _ := paths[openApiValidatedPath].(map[string]any)
    operation, _ := pathItem["post"].(map[string]any)
    requestBody, _ := operation["requestBody"].(map[string]any)
    content, _ := requestBody["content"].(map[string]any)
    mediaType, _ := content["application/json"].(map[string]any)
    schemaReference, _ := mediaType["schema"].(map[string]any)
    reference, _ := schemaReference["$ref"].(string)
    if false == strings.HasPrefix(reference, "#/components/schemas/") {
        fail("%s: post %s references no request schema (%q)", openApiLabel, openApiValidatedPath, reference)
    }

    components, _ := document["components"].(map[string]any)
    schemas, _ := components["schemas"].(map[string]any)
    schema, _ := schemas[strings.TrimPrefix(reference, "#/components/schemas/")].(map[string]any)
    properties, _ := schema["properties"].(map[string]any)

    requiredList := map[string]bool{}
    if requiredValues, isList := schema["required"].([]any); true == isList {
        for _, value := range requiredValues {
            if name, isString := value.(string); true == isString {
                requiredList[name] = true
            }
        }
    }
    for _, name := range []string{"name", "description", "categoryId", "price", "currencyId"} {
        if false == requiredList[name] {
            fail("%s: %s does not require %q, which the request type marks notBlank (required %v)", openApiLabel, reference, name, schema["required"])
        }
    }
    if true == requiredList["id"] || true == requiredList["stock"] {
        fail("%s: %s requires an optional field (required %v)", openApiLabel, reference, schema["required"])
    }

    expectedList := []struct {
        property string
        keyword  string
        value    any
    }{
        {"name", "minLength", float64(2)},
        {"name", "maxLength", float64(120)},
        {"id", "maxLength", float64(60)},
        {"price", "minimum", float64(0)},
        {"price", "exclusiveMinimum", true},
        {"stock", "minimum", float64(-1)},
    }
    if false == target.ecmaIncompatiblePatternOmitted {
        expectedList = append(expectedList, struct {
            property string
            keyword  string
            value    any
        }{"id", "pattern", `^\S+$`})
    }
    for _, expected := range expectedList {
        property, _ := properties[expected.property].(map[string]any)
        if expected.value != property[expected.keyword] {
            fail("%s: %s.%s carries %s %v, wanted %v from the validate tag", openApiLabel, reference, expected.property, expected.keyword, property[expected.keyword], expected.value)
        }
    }
    idProperty, _ := properties["id"].(map[string]any)
    if false == target.ecmaIncompatiblePatternOmitted {
        pass("post %s references %s, which requires the notBlank fields and carries the length, pattern and bound constraints of the validate tags", openApiValidatedPath, reference)

        return
    }
    if nil != idProperty["pattern"] {
        fail("%s: %s.id publishes pattern %v, which holds \\S that ECMA-262 reads otherwise than RE2", openApiLabel, reference, idProperty["pattern"])
    }
    if idDescription, _ := idProperty["description"].(string); false == strings.Contains(idDescription, "`regex`") {
        fail("%s: %s.id leaves its regex rule out without naming it in the description (%q)", openApiLabel, reference, idDescription)
    }
    pass("post %s references %s, which requires the notBlank fields, carries the length and bound constraints of the validate tags and names the RE2-only regex it leaves out", openApiValidatedPath, reference)
}
