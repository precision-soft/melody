package handler

import (
    "errors"
    nethttp "net/http"
    "sync"

    "github.com/precision-soft/melody/v4/.example/entity"
    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/page"
    melodybag "github.com/precision-soft/melody/v4/bag"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodytranslation "github.com/precision-soft/melody/v4/translation"
    melodytranslationcontract "github.com/precision-soft/melody/v4/translation/contract"
)

/* each message id is also its placeholder's name in the page */
const (
    CatalogueMessageTitle         = "catalogue.title"
    CatalogueMessageSubtitle      = "catalogue.subtitle"
    CatalogueMessageCategories    = "catalogue.categories"
    CatalogueMessageCurrencies    = "catalogue.currencies"
    CatalogueMessageColumnId      = "catalogue.column.id"
    CatalogueMessageColumnName    = "catalogue.column.name"
    CatalogueMessageColumnCode    = "catalogue.column.code"
    CatalogueMessageColumnAction  = "catalogue.column.actions"
    CatalogueMessageProductCount  = "catalogue.products"
    CatalogueMessageEmpty         = "catalogue.empty"
    CatalogueMessageLoading       = "catalogue.loading"
    CatalogueMessageAdd           = "catalogue.add"
    CatalogueMessageRename        = "catalogue.rename"
    CatalogueMessageDelete        = "catalogue.delete"
    CatalogueMessagePromptRename  = "catalogue.prompt.rename"
    CatalogueMessageConfirmDelete = "catalogue.confirm.delete"
)

func CatalogueHeadingMessageList() []string {
    return []string{
        CatalogueMessageTitle,
        CatalogueMessageSubtitle,
        CatalogueMessageCategories,
        CatalogueMessageCurrencies,
        CatalogueMessageColumnId,
        CatalogueMessageColumnName,
        CatalogueMessageColumnCode,
        CatalogueMessageColumnAction,
        CatalogueMessageEmpty,
        CatalogueMessageLoading,
        CatalogueMessageAdd,
        CatalogueMessageRename,
        CatalogueMessageDelete,
        CatalogueMessagePromptRename,
        CatalogueMessageConfirmDelete,
    }
}

type ProductCounter func(runtimeInstance melodycontainercontract.Runtime) (int, error)

func CataloguePageHandler(productCounter ProductCounter) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        translator := melodytranslation.TranslatorMustFromRuntime(runtimeInstance)
        locale := melodybag.StringOrDefault(request.Attributes(), melodyhttp.RouteAttributeLocale, "")

        textList := map[string]string{"locale": locale, CatalogueMessageProductCount: ""}
        for _, messageId := range CatalogueHeadingMessageList() {
            text, translateErr := translate(runtimeInstance, translator, messageId, melodytranslationcontract.TranslateOptions{Locale: locale})
            if nil != translateErr {
                return nil, translateErr
            }

            textList[messageId] = text
        }

        /* the count is shown only to a viewer the products door admits */
        if true == melodysecurity.IsGranted(runtimeInstance, entity.RoleEditor) {
            productCount, countErr := productCounter(runtimeInstance)
            if nil != countErr {
                return nil, countErr
            }

            productCountText, translateErr := translate(runtimeInstance, translator, CatalogueMessageProductCount, melodytranslationcontract.TranslateOptions{Parameters: map[string]any{"count": productCount}, Locale: locale})
            if nil != translateErr {
                return nil, translateErr
            }

            textList[CatalogueMessageProductCount] = productCountText
        }

        return page.HtmlWith(runtimeInstance, request, nethttp.StatusOK, page.CatalogueHtml, textList), nil
    }
}

var missingMessageWarned sync.Map

/* a pattern that cannot render fails the page rather than rendering half of it */
func translate(runtimeInstance melodycontainercontract.Runtime, translator melodytranslationcontract.Translator, messageId string, options melodytranslationcontract.TranslateOptions) (string, error) {
    message, translateErr := translator.Translate(messageId, options)
    if nil == translateErr {
        return message, nil
    }

    if false == errors.Is(translateErr, melodytranslation.ErrMessageNotFound) {
        return "", translateErr
    }

    /* once per locale and message per process, so the page shows its id without flooding the journal */
    if _, warned := missingMessageWarned.LoadOrStore(options.Locale+"\x00"+messageId, true); false == warned {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "catalogue page message missing, its id rendered",
            melodyloggingcontract.Context{"messageId": messageId, "locale": options.Locale},
        )
    }

    return message, nil
}
