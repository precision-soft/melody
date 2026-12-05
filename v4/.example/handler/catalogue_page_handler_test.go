package handler

import (
    "bytes"
    "context"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    melodytranslation "github.com/precision-soft/melody/v4/translation"
    melodytranslationcontract "github.com/precision-soft/melody/v4/translation/contract"
)

type failingTranslator struct {
    err error
}

func (instance failingTranslator) Translate(messageId string, options melodytranslationcontract.TranslateOptions) (string, error) {
    return "", instance.err
}

func (instance failingTranslator) HasMessage(messageId string, options melodytranslationcontract.TranslateOptions) bool {
    return true
}

func catalogueTestTranslator() melodytranslationcontract.Translator {
    english := melodytranslation.NewMapCatalog("en")
    english.Add("messages", CatalogueMessageTitle, "Catalogue")
    english.Add("messages", CatalogueMessageProductCount, "{count, plural, one {# product in the catalogue} other {# products in the catalogue}}")

    romanian := melodytranslation.NewMapCatalog("ro")
    romanian.Add("messages", CatalogueMessageTitle, "Catalog")
    romanian.Add("messages", CatalogueMessageProductCount, "{count, plural, one {# produs în catalog} few {# produse în catalog} other {# de produse în catalog}}")

    return melodytranslation.NewManager(melodytranslation.ManagerConfig{Catalogs: []melodytranslationcontract.Catalog{english, romanian}, FallbackLocales: []string{"en"}})
}

func serveCataloguePage(t *testing.T, translator melodytranslationcontract.Translator, routeLocale string, productCounter ProductCounter) (melodyhttpcontract.Response, error) {
    t.Helper()

    return serveCataloguePageTo(t, translator, routeLocale, productCounter, nil, entity.RoleUser, entity.RoleEditor)
}

func serveCataloguePageTo(t *testing.T, translator melodytranslationcontract.Translator, routeLocale string, productCounter ProductCounter, journal *bytes.Buffer, roles ...string) (melodyhttpcontract.Response, error) {
    t.Helper()

    router := melodyhttp.NewRouter()
    router.Handle("/:_locale/catalogue/", CataloguePageHandler(productCounter), melodyhttp.RouteOptions{Name: "example.catalogue.page.localized", Methods: []string{"GET"}, Locales: []string{routeLocale}})

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister(
        containerInstance,
        melodyhttp.ServiceRouteRegistry,
        func(resolver melodycontainercontract.Resolver) (melodyhttpcontract.RouteRegistry, error) {
            return router.RouteRegistry(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    melodycontainer.MustRegister(
        containerInstance,
        melodytranslation.ServiceTranslator,
        func(resolver melodycontainercontract.Resolver) (melodytranslationcontract.Translator, error) {
            return translator, nil
        },
        melodycontainer.RegisterOptions{},
    )
    if nil != journal {
        melodycontainer.MustRegister(containerInstance, melodylogging.ServiceLogger, func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewJsonLogger(journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug}), nil
        }, melodycontainer.RegisterOptions{})
    }

    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    firewall := melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{
        TokenSource:        melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}),
        Name:               "main",
        Matcher:            melodysecurity.NewPathPrefixMatcher("/"),
        MatcherDescription: "prefix /",
    })
    melodysecurity.SecurityContextSetOnRuntime(runtimeInstance, melodysecurity.NewSecurityContext(firewall, melodysecurity.NewAuthenticatedToken("user-2", roles, nil)))

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/"+routeLocale+"/catalogue/", nil)
    request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("catalogue-test", time.Now())})
    request.Attributes().Set(melodyhttp.RouteAttributeLocale, routeLocale)

    return CataloguePageHandler(productCounter)(runtimeInstance, httptest.NewRecorder(), request)
}

func countingProducts(count int) ProductCounter {
    return func(runtimeInstance melodycontainercontract.Runtime) (int, error) {
        return count, nil
    }
}

func cataloguePageBody(t *testing.T, response melodyhttpcontract.Response) string {
    t.Helper()

    body, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("read the page: %v", readErr)
    }

    return string(body)
}

func TestCataloguePageHandler_RendersTheHeadingsAndTheProductCountInTheRouteLocale(t *testing.T) {
    expectations := []struct {
        locale       string
        count        int
        title        string
        productCount string
    }{
        {"en", 1, "Catalogue", "1 product in the catalogue"},
        {"en", 6, "Catalogue", "6 products in the catalogue"},
        {"ro", 6, "Catalog", "6 produse în catalog"},
        {"ro-RO", 20, "Catalog", "20 de produse în catalog"},
    }

    for _, expectation := range expectations {
        response, handlerErr := serveCataloguePage(t, catalogueTestTranslator(), expectation.locale, countingProducts(expectation.count))
        if nil != handlerErr {
            t.Fatalf("%s: %v", expectation.locale, handlerErr)
        }

        body := cataloguePageBody(t, response)
        for _, expected := range []string{`<html lang="` + expectation.locale + `">`, "<title>" + expectation.title + "</title>", `id="productCount">` + expectation.productCount + "</div>"} {
            if false == strings.Contains(body, expected) {
                t.Fatalf("%s %d: expected %q in the page", expectation.locale, expectation.count, expected)
            }
        }
    }
}

func TestCataloguePageHandler_AMessageNoCatalogueCarriesShowsItsId(t *testing.T) {
    response, handlerErr := serveCataloguePage(t, catalogueTestTranslator(), "en", countingProducts(1))
    if nil != handlerErr {
        t.Fatalf("unexpected error: %v", handlerErr)
    }

    if false == strings.Contains(cataloguePageBody(t, response), ">"+CatalogueMessageCurrencies+"</div>") {
        t.Fatalf("expected the untranslated heading shown as its id")
    }
}

func TestCataloguePageHandler_ATranslationErrorOrACountErrorFailsThePage(t *testing.T) {
    translationErr := errors.New("the pattern does not parse")
    if _, handlerErr := serveCataloguePage(t, failingTranslator{err: translationErr}, "en", countingProducts(1)); false == errors.Is(handlerErr, translationErr) {
        t.Fatalf("expected the translation error answered, got %v", handlerErr)
    }

    countErr := errors.New("the catalogue does not answer")
    if _, handlerErr := serveCataloguePage(t, catalogueTestTranslator(), "en", func(runtimeInstance melodycontainercontract.Runtime) (int, error) {
        return 0, countErr
    }); false == errors.Is(handlerErr, countErr) {
        t.Fatalf("expected the count error answered, got %v", handlerErr)
    }
}

func TestCataloguePageHandler_TheProductCountIsShownToAnEditorAloneAndCountedForNoOther(t *testing.T) {
    counted := 0
    productCounter := func(runtimeInstance melodycontainercontract.Runtime) (int, error) {
        counted++

        return 6, nil
    }

    userResponse, userErr := serveCataloguePageTo(t, catalogueTestTranslator(), "en", productCounter, nil, entity.RoleUser)
    if nil != userErr {
        t.Fatalf("user: %v", userErr)
    }

    if userBody := cataloguePageBody(t, userResponse); 0 != counted || false == strings.Contains(userBody, `id="productCount"></div>`) || true == strings.Contains(userBody, "products in the catalogue") {
        t.Fatalf("expected no count read nor shown to a user, counted %d", counted)
    }

    editorResponse, editorErr := serveCataloguePageTo(t, catalogueTestTranslator(), "en", productCounter, nil, entity.RoleUser, entity.RoleEditor)
    if nil != editorErr {
        t.Fatalf("editor: %v", editorErr)
    }

    if 1 != counted || false == strings.Contains(cataloguePageBody(t, editorResponse), `id="productCount">6 products in the catalogue</div>`) {
        t.Fatalf("expected the count read once and shown to an editor, counted %d", counted)
    }
}

func TestCataloguePageHandler_AMissingMessageIsJournalledOncePerLocaleAndMessage(t *testing.T) {
    journal := &bytes.Buffer{}

    for range 2 {
        if _, handlerErr := serveCataloguePageTo(t, catalogueTestTranslator(), "en-ZZ", countingProducts(1), journal, entity.RoleUser, entity.RoleEditor); nil != handlerErr {
            t.Fatalf("unexpected error: %v", handlerErr)
        }
    }

    if 1 != strings.Count(journal.String(), `"messageId":"`+CatalogueMessageCurrencies+`"`) || 0 != strings.Count(journal.String(), `"messageId":"`+CatalogueMessageTitle+`"`) {
        t.Fatalf("expected one warning for the missing message across two views and none for a present one, got %s", journal.String())
    }
}
