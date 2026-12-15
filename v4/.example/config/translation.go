package config

import (
    "github.com/precision-soft/melody/v4/.example/handler"
    melodytranslation "github.com/precision-soft/melody/v4/translation"
    melodytranslationcontract "github.com/precision-soft/melody/v4/translation/contract"
)

func (instance *Module) buildTranslation() {
    /* the application's default locale is the chain's last link, read from kernel.default_locale rather than spelled again */
    instance.translator = melodytranslation.NewManager(melodytranslation.ManagerConfig{
        Catalogs:        translationCatalogList(),
        FallbackLocales: []string{instance.configuration.Http().DefaultLocale()},
    })
}

func translationCatalogList() []melodytranslationcontract.Catalog {
    english := melodytranslation.NewMapCatalog("en")
    english.Add(handler.CatalogueMessageTitle, "messages", "Catalogue")
    english.Add(handler.CatalogueMessageSubtitle, "messages", "Categories and currencies")
    english.Add(handler.CatalogueMessageCategories, "messages", "Categories")
    english.Add(handler.CatalogueMessageCurrencies, "messages", "Currencies")
    english.Add(handler.CatalogueMessageColumnId, "messages", "Id")
    english.Add(handler.CatalogueMessageColumnName, "messages", "Name")
    english.Add(handler.CatalogueMessageColumnCode, "messages", "Code")
    english.Add(handler.CatalogueMessageColumnAction, "messages", "Actions")
    english.Add(handler.CatalogueMessageEmpty, "messages", "Nothing recorded.")
    english.Add(handler.CatalogueMessageLoading, "messages", "Loading the catalogue...")
    english.Add(handler.CatalogueMessageAdd, "messages", "Add")
    english.Add(handler.CatalogueMessageRename, "messages", "Rename")
    english.Add(handler.CatalogueMessageDelete, "messages", "Delete")
    english.Add(handler.CatalogueMessagePromptRename, "messages", "New name for")
    english.Add(handler.CatalogueMessageConfirmDelete, "messages", "Delete the category")
    english.Add(handler.CatalogueMessageProductCount, "messages", "{count, plural, =0 {No product in the catalogue} one {# product in the catalogue} other {# products in the catalogue}}")

    romanian := melodytranslation.NewMapCatalog("ro")
    romanian.Add(handler.CatalogueMessageTitle, "messages", "Catalog")
    romanian.Add(handler.CatalogueMessageSubtitle, "messages", "Categorii și monede")
    romanian.Add(handler.CatalogueMessageCategories, "messages", "Categorii")
    romanian.Add(handler.CatalogueMessageCurrencies, "messages", "Monede")
    romanian.Add(handler.CatalogueMessageColumnId, "messages", "Id")
    romanian.Add(handler.CatalogueMessageColumnName, "messages", "Nume")
    romanian.Add(handler.CatalogueMessageColumnCode, "messages", "Cod")
    romanian.Add(handler.CatalogueMessageColumnAction, "messages", "Acțiuni")
    romanian.Add(handler.CatalogueMessageEmpty, "messages", "Nimic înregistrat.")
    romanian.Add(handler.CatalogueMessageLoading, "messages", "Se încarcă catalogul...")
    romanian.Add(handler.CatalogueMessageAdd, "messages", "Adaugă")
    romanian.Add(handler.CatalogueMessageRename, "messages", "Redenumește")
    romanian.Add(handler.CatalogueMessageDelete, "messages", "Șterge")
    romanian.Add(handler.CatalogueMessagePromptRename, "messages", "Nume nou pentru")
    romanian.Add(handler.CatalogueMessageConfirmDelete, "messages", "Ștergi categoria")
    /* Romanian reads 2 to 19, and a number whose last two digits are 1 to 19, in the few category, and every other count past one takes "de" before the noun */
    romanian.Add(handler.CatalogueMessageProductCount, "messages", "{count, plural, =0 {Niciun produs în catalog} one {# produs în catalog} few {# produse în catalog} other {# de produse în catalog}}")

    return []melodytranslationcontract.Catalog{english, romanian}
}
