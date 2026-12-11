package config

import (
    "testing"

    "github.com/precision-soft/melody/v4/.example/handler"
    melodytranslation "github.com/precision-soft/melody/v4/translation"
    melodytranslationcontract "github.com/precision-soft/melody/v4/translation/contract"
)

func TestTranslationCatalogList_EachCatalogueCarriesEveryMessageOfTheCataloguePage(t *testing.T) {
    catalogList := translationCatalogList()
    if 2 != len(catalogList) {
        t.Fatalf("expected the english and the romanian catalogues, got %d", len(catalogList))
    }

    for _, catalog := range catalogList {
        for _, messageId := range append(handler.CatalogueHeadingMessageList(), handler.CatalogueMessageProductCount) {
            if message, found := catalog.Get(messageId, "messages"); false == found || "" == message {
                t.Fatalf("%s: expected %s carried, got %q", catalog.Locale(), messageId, message)
            }
        }
    }
}

func TestTranslationCatalogList_TheProductCountReadsEachPluralBranchOfBothLocales(t *testing.T) {
    translator := melodytranslation.NewManager(melodytranslation.ManagerConfig{Catalogs: translationCatalogList(), FallbackLocales: []string{"en"}})

    expectations := []struct {
        locale   string
        count    int
        expected string
    }{
        {"en", 0, "No product in the catalogue"},
        {"en", 1, "1 product in the catalogue"},
        {"en", 7, "7 products in the catalogue"},
        {"ro", 0, "Niciun produs în catalog"},
        {"ro", 1, "1 produs în catalog"},
        {"ro", 7, "7 produse în catalog"},
        {"ro", 20, "20 de produse în catalog"},
        {"ro", 101, "101 produse în catalog"},
        {"ro-RO", 2, "2 produse în catalog"},
    }

    for _, expectation := range expectations {
        text, translateErr := translator.Translate(handler.CatalogueMessageProductCount, melodytranslationcontract.TranslateOptions{Locale: expectation.locale, Parameters: map[string]any{"count": expectation.count}})
        if nil != translateErr || expectation.expected != text {
            t.Fatalf("%s %d: expected %q, got %q: %v", expectation.locale, expectation.count, expectation.expected, text, translateErr)
        }
    }
}
