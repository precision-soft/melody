package main

import (
    "encoding/json"
    "fmt"
    "net/http"
    "strings"
)

const translationLabel = "translation"

/* every probe is anonymous: the locale prefix is public under the route's locales */
func translationRoute(locale string) string {
    return "/" + locale + "/i18n/greeting/"
}

type translationPayload struct {
    Locale   string `json:"locale"`
    Greeting string `json:"greeting"`
    Cart     string `json:"cart"`
}

/* sends no Accept-Language: no v3 code path reads it */
func runTranslationCheck(target supervisedExample) {
    baseUrl := target.baseUrl

    client := newLiveExampleClient(baseUrl)

    if true == target.catalogueTranslated {
        assertCataloguePageTranslated(target)
        assertHealthSuccessNegotiation(client)
        assertTokenFirewallJsonEntryPoint(target, client)

        return
    }

    assertTranslationCatalogue(client, "en", "Ada", "Hello, Ada!")
    assertTranslationCatalogue(client, "ro", "Ada", "Salut, Ada!")

    assertTranslationPlural(client, "en", 0, "Your cart is empty")
    assertTranslationPlural(client, "en", 1, "1 item in your cart")
    assertTranslationPlural(client, "en", 7, "7 items in your cart")

    assertTranslationPlural(client, "ro", 0, "Coșul este gol")
    assertTranslationPlural(client, "ro", 1, "1 produs în coș")
    assertTranslationPlural(client, "ro", 7, "7 produse în coș")
    assertTranslationPlural(client, "ro", 20, "20 de produse în coș")
    assertTranslationPlural(client, "ro", 101, "101 produse în coș")

    pass("both catalogues answered their ICU plural branches, the exact-zero one included, and Romanian's few apart from its other")

    assertTranslationSuccessNegotiation(target, client)
    assertTranslationUnservedLocale(client)
    assertTranslationRegionFallback(client)
    assertTokenFirewallJsonEntryPoint(target, client)
}

func assertTranslationCatalogue(client *liveExampleClient, locale string, name string, expected string) {
    payload := translationPayload{}
    path := fmt.Sprintf("%s?name=%s&count=1", translationRoute(locale), name)

    response := client.get(translationLabel, path)
    requireLiveExampleStatus(translationLabel, path, response, http.StatusOK)
    decodeLiveExamplePayload(translationLabel, response, &payload)

    if expected != payload.Greeting {
        fail(
            "%s: the %s catalogue rendered the greeting as %q, wanted %q",
            translationLabel,
            locale,
            payload.Greeting,
            expected,
        )
    }
    if locale != payload.Locale {
        fail("%s: the handler echoed locale %q for a request that asked for %q", translationLabel, payload.Locale, locale)
    }

    pass("the %s catalogue rendered the greeting with its placeholder filled (%q)", locale, payload.Greeting)
}

func assertTranslationPlural(client *liveExampleClient, locale string, count int, expected string) {
    payload := translationPayload{}
    path := fmt.Sprintf("%s?count=%d", translationRoute(locale), count)

    response := client.get(translationLabel, path)
    requireLiveExampleStatus(translationLabel, path, response, http.StatusOK)
    decodeLiveExamplePayload(translationLabel, response, &payload)

    if expected != payload.Cart {
        fail(
            "%s: the %s catalogue rendered count=%d as %q, wanted %q",
            translationLabel,
            locale,
            count,
            payload.Cart,
            expected,
        )
    }
}

func assertTranslationUnservedLocale(client *liveExampleClient) {
    for _, path := range []string{translationRoute("de") + "?name=Ada", "/i18n/greeting/?locale=ro&name=Ada"} {
        response := client.get(translationLabel, path)
        if http.StatusUnauthorized != response.statusCode || true == strings.Contains(response.bodyText(), "Ada") {
            fail("%s: %s answered %d %s, wanted the catch-all's 401 and no greeting", translationLabel, path, response.statusCode, exampleTruncate(response.bodyText()))
        }
    }

    pass("an unlisted locale and the old query spelling are refused 401 by the catch-all rather than served a greeting")
}

func assertTranslationRegionFallback(client *liveExampleClient) {
    payload := translationPayload{}
    path := translationRoute("ro-RO") + "?name=Ada&count=1"

    response := client.get(translationLabel, path)
    requireLiveExampleStatus(translationLabel, path, response, http.StatusOK)
    decodeLiveExamplePayload(translationLabel, response, &payload)

    if "Salut, Ada!" != payload.Greeting {
        fail(
            "%s: ro-RO rendered the greeting as %q, wanted the base ro catalogue's %q — the region-qualified tag did not fall back to its language",
            translationLabel,
            payload.Greeting,
            "Salut, Ada!",
        )
    }
    if "1 produs în coș" != payload.Cart {
        fail("%s: ro-RO rendered count=1 as %q, wanted the base ro catalogue's singular", translationLabel, payload.Cart)
    }

    pass("a region-qualified locale (ro-RO) fell back to its base language catalogue")
}

func assertTokenFirewallJsonEntryPoint(target supervisedExample, client *liveExampleClient) {
    path := "/secure/me/"

    response := client.call(translationLabel, liveExampleRequest{
        method:     "GET",
        path:       path,
        headerList: map[string]string{"Accept": "text/html"},
    })

    if http.StatusFound == response.statusCode {
        fail(
            "%s: %s answered 302 to %q for an html request — the token firewall inherited the global login entry point instead of its own json one, so an api client follows the redirect and parses the login page as its payload",
            translationLabel,
            path,
            response.location,
        )
    }
    if http.StatusUnauthorized != response.statusCode {
        fail(
            "%s: %s answered %d to an unauthenticated html request, wanted 401 from the token firewall's json entry point: %s",
            translationLabel,
            path,
            response.statusCode,
            exampleTruncate(response.bodyText()),
        )
    }
    if "" != response.location {
        fail("%s: the 401 from %s carried a Location header (%q), so it is still redirecting", translationLabel, path, response.location)
    }

    if false == strings.Contains(response.contentType, "application/json") {
        fail(
            "%s: the 401 from %s is %q, wanted application/json from the firewall's own entry point",
            translationLabel,
            path,
            response.contentType,
        )
    }

    /* the framework's error body, not the presenter's envelope: the entry point answers before any handler */
    errorPayload := struct {
        Error string `json:"error"`
        Time  string `json:"time"`
    }{}
    decodeErr := json.Unmarshal(response.body, &errorPayload)
    if true == target.errorBodyCarriesObject {
        objectPayload := struct {
            Error struct {
                Message string `json:"message"`
            } `json:"error"`
            Time string `json:"time"`
        }{}
        decodeErr = json.Unmarshal(response.body, &objectPayload)
        errorPayload.Error = objectPayload.Error.Message
        errorPayload.Time = objectPayload.Time
    }
    if nil != decodeErr {
        fail(
            "%s: the 401 from %s is not the framework's json error body (%v): %s",
            translationLabel,
            path,
            decodeErr,
            exampleTruncate(response.bodyText()),
        )
    }
    if "" == errorPayload.Error || "" == errorPayload.Time {
        fail("%s: the 401 from %s carries no error message or no time: %s", translationLabel, path, exampleTruncate(response.bodyText()))
    }

    /* a handler's own 401 carries no WWW-Authenticate */
    if "" == response.headerList.Get("WWW-Authenticate") {
        fail(
            "%s: the 401 from %s carries no WWW-Authenticate header — the refusal did not come from the token firewall's json entry point",
            translationLabel,
            path,
        )
    }

    pass(
        "the token firewall answered 401 json (error=%q, WWW-Authenticate=%q) to an Accept: text/html request — its entry point overrides the global 302",
        errorPayload.Error,
        response.headerList.Get("WWW-Authenticate"),
    )
}

/* text/plain renders the success envelope in the %v form; structured rendering is the next major's */
func assertTranslationSuccessNegotiation(target supervisedExample, client *liveExampleClient) {
    path := translationRoute("ro") + "?name=Ada&count=2"

    refused := client.call(translationLabel, liveExampleRequest{method: "GET", path: path, headerList: map[string]string{"Accept": "application/json;q=0, text/plain;q=0"}})
    if http.StatusNotAcceptable != refused.statusCode || 0 != len(refused.body) {
        fail("%s: a greeting asked for with every type refused answered %d %q, wanted 406 with no body", translationLabel, refused.statusCode, refused.body)
    }

    expectedText := "{true {ro Salut, Ada! 2 produse în coș} [] map[] []}"
    if true == target.plainTextStructured {
        expectedText = "success: true\npayload:\n  locale: ro\n  greeting: Salut, Ada!\n  cart: 2 produse în coș\nerrors:\n"
    }

    text := client.call(translationLabel, liveExampleRequest{method: "GET", path: path, headerList: map[string]string{"Accept": "text/plain"}})
    if http.StatusOK != text.statusCode || false == strings.HasPrefix(text.contentType, "text/plain") || expectedText != string(text.body) {
        fail("%s: a greeting asked for as text/plain answered %d %q %q, wanted 200 and the serializer's rendering of the envelope", translationLabel, text.statusCode, text.contentType, text.body)
    }

    pass("%s: the greeting answers 406 with no body when every type is refused, and a text/plain client the serializer's rendering of the envelope", translationLabel)
}

/* romanian reads few apart from other and puts "de" before the noun past nineteen */
func cataloguePageProductCount(locale string, count int) string {
    if "en" == locale {
        switch count {
        case 0:
            return "No product in the catalogue"
        case 1:
            return "1 product in the catalogue"
        default:
            return fmt.Sprintf("%d products in the catalogue", count)
        }
    }

    lastTwoDigits := count % 100
    switch {
    case 0 == count:
        return "Niciun produs în catalog"
    case 1 == count:
        return "1 produs în catalog"
    case 1 <= lastTwoDigits && 19 >= lastTwoDigits:
        return fmt.Sprintf("%d produse în catalog", count)
    default:
        return fmt.Sprintf("%d de produse în catalog", count)
    }
}

func assertCataloguePageTranslated(target supervisedExample) {
    client := newSignedInLiveExampleClient(target, exampleHttpEditorUsername, exampleHttpEditorPassword)

    listing := client.get(translationLabel, "/products/api/read/")
    requireLiveExampleStatus(translationLabel, "/products/api/read/", listing, http.StatusOK)
    products := []map[string]any{}
    decodeLiveExamplePayload(translationLabel, listing, &products)

    for _, expectation := range []struct {
        path            string
        locale          string
        catalogueLocale string
        headingList     []string
    }{
        {"/en/catalogue/", "en", "en", []string{"<title>Catalogue</title>", "</i>Categories</div>", "</i>Currencies</div>", ">Categories and currencies</div>"}},
        {"/ro/catalogue/", "ro", "ro", []string{"<title>Catalog</title>", "</i>Categorii</div>", "</i>Monede</div>", ">Categorii și monede</div>"}},
        {"/ro-RO/catalogue/", "ro-RO", "ro", []string{"<title>Catalog</title>", "</i>Categorii</div>"}},
        {"/catalogue/", "en", "en", []string{"<title>Catalogue</title>", "</i>Categories</div>"}},
    } {
        response := client.call(translationLabel, liveExampleRequest{method: "GET", path: expectation.path, headerList: map[string]string{"Accept": "text/html"}})
        requireLiveExampleStatus(translationLabel, expectation.path, response, http.StatusOK)

        body := response.bodyText()
        expectedList := append([]string{
            `<html lang="` + expectation.locale + `">`,
            `id="productCount">` + cataloguePageProductCount(expectation.catalogueLocale, len(products)) + "</div>",
        }, expectation.headingList...)
        for _, expected := range expectedList {
            if false == strings.Contains(body, expected) {
                fail("%s: %s does not carry %q: %s", translationLabel, expectation.path, expected, exampleTruncate(body))
            }
        }
    }

    pass("the catalogue page renders its headings and its count of %d products in english and in romanian, ro-RO through ro and the unprefixed path in the default locale", len(products))

    unlisted := client.call(translationLabel, liveExampleRequest{method: "GET", path: "/de/catalogue/", headerList: map[string]string{"Accept": "text/html"}})
    requireLiveExampleStatus(translationLabel, "/de/catalogue/", unlisted, http.StatusNotFound)
    pass("a locale the catalogue page does not serve, /de/catalogue/, matches no route: 404")

    userClient := newSignedInLiveExampleClient(target, exampleHttpUserUsername, exampleHttpUserPassword)
    userPage := userClient.call(translationLabel, liveExampleRequest{method: "GET", path: "/en/catalogue/", headerList: map[string]string{"Accept": "text/html"}})
    requireLiveExampleStatus(translationLabel, "/en/catalogue/ as user", userPage, http.StatusOK)
    if false == strings.Contains(userPage.bodyText(), `id="productCount"></div>`) {
        fail("%s: /en/catalogue/ shows a product count to a user the products door refuses: %s", translationLabel, exampleTruncate(userPage.bodyText()))
    }
    pass("the catalogue page shows no product count to a user without ROLE_EDITOR")
}

func assertHealthSuccessNegotiation(client *liveExampleClient) {
    path := "/health"

    refused := client.call(translationLabel, liveExampleRequest{method: "GET", path: path, headerList: map[string]string{"Accept": "application/json;q=0, text/plain;q=0"}})
    if http.StatusNotAcceptable != refused.statusCode || 0 != len(refused.body) {
        fail("%s: the health probe asked for with every type refused answered %d %q, wanted 406 with no body", translationLabel, refused.statusCode, refused.body)
    }

    text := client.call(translationLabel, liveExampleRequest{method: "GET", path: path, headerList: map[string]string{"Accept": "text/plain"}})
    body := string(text.body)
    if http.StatusOK != text.statusCode || false == strings.HasPrefix(text.contentType, "text/plain") || false == strings.HasPrefix(body, "success: true\npayload:\n  status: ok\n  version: ") || false == strings.HasSuffix(body, "\nerrors:\n") {
        fail("%s: the health probe asked for as text/plain answered %d %q %q, wanted 200 and the serializer's rendering of the envelope", translationLabel, text.statusCode, text.contentType, text.body)
    }

    pass("%s: the health probe answers 406 with no body when every type is refused, and a text/plain client the serializer's rendering of the envelope", translationLabel)
}
