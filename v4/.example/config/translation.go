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
    english.Add("messages", handler.CatalogueMessageTitle, "Catalogue")
    english.Add("messages", handler.CatalogueMessageSubtitle, "Categories and currencies")
    english.Add("messages", handler.CatalogueMessageCategories, "Categories")
    english.Add("messages", handler.CatalogueMessageCurrencies, "Currencies")
    english.Add("messages", handler.CatalogueMessageColumnId, "Id")
    english.Add("messages", handler.CatalogueMessageColumnName, "Name")
    english.Add("messages", handler.CatalogueMessageColumnCode, "Code")
    english.Add("messages", handler.CatalogueMessageColumnAction, "Actions")
    english.Add("messages", handler.CatalogueMessageEmpty, "Nothing recorded.")
    english.Add("messages", handler.CatalogueMessageLoading, "Loading the catalogue...")
    english.Add("messages", handler.CatalogueMessageAdd, "Add")
    english.Add("messages", handler.CatalogueMessageRename, "Rename")
    english.Add("messages", handler.CatalogueMessageDelete, "Delete")
    english.Add("messages", handler.CatalogueMessagePromptRename, "New name for")
    english.Add("messages", handler.CatalogueMessageConfirmDelete, "Delete the category")
    english.Add("messages", handler.CatalogueMessageProductCount, "{count, plural, =0 {No product in the catalogue} one {# product in the catalogue} other {# products in the catalogue}}")

    romanian := melodytranslation.NewMapCatalog("ro")
    romanian.Add("messages", handler.CatalogueMessageTitle, "Catalog")
    romanian.Add("messages", handler.CatalogueMessageSubtitle, "Categorii și monede")
    romanian.Add("messages", handler.CatalogueMessageCategories, "Categorii")
    romanian.Add("messages", handler.CatalogueMessageCurrencies, "Monede")
    romanian.Add("messages", handler.CatalogueMessageColumnId, "Id")
    romanian.Add("messages", handler.CatalogueMessageColumnName, "Nume")
    romanian.Add("messages", handler.CatalogueMessageColumnCode, "Cod")
    romanian.Add("messages", handler.CatalogueMessageColumnAction, "Acțiuni")
    romanian.Add("messages", handler.CatalogueMessageEmpty, "Nimic înregistrat.")
    romanian.Add("messages", handler.CatalogueMessageLoading, "Se încarcă catalogul...")
    romanian.Add("messages", handler.CatalogueMessageAdd, "Adaugă")
    romanian.Add("messages", handler.CatalogueMessageRename, "Redenumește")
    romanian.Add("messages", handler.CatalogueMessageDelete, "Șterge")
    romanian.Add("messages", handler.CatalogueMessagePromptRename, "Nume nou pentru")
    romanian.Add("messages", handler.CatalogueMessageConfirmDelete, "Ștergi categoria")
    /* Romanian reads 2 to 19, and a number whose last two digits are 1 to 19, in the few category, and every other count past one takes "de" before the noun */
    romanian.Add("messages", handler.CatalogueMessageProductCount, "{count, plural, =0 {Niciun produs în catalog} one {# produs în catalog} few {# produse în catalog} other {# de produse în catalog}}")

    return []melodytranslationcontract.Catalog{english, romanian}
}
