package product

import (
    "errors"
    "fmt"
    "math"
    nethttp "net/http"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/handler/category"
    "github.com/precision-soft/melody/v4/.example/handler/currency"
    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/service"
    melodybag "github.com/precision-soft/melody/v4/bag"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

const convertedCurrencyQueryParameter = "currency"

func ApiReadAllHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

        products, listErr := productService.List(runtimeInstance)
        if nil != listErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to list products", listErr), nil
        }

        payload := make(readAllResponse, 0, len(products))

        for _, product := range products {
            if nil == product {
                continue
            }

            payload = append(payload, mapProduct(product))
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, payload), nil
    }
}

func ApiReadHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        id, exists := request.Parameter("id")
        if false == exists {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "id is required"), nil
        }

        id = strings.TrimSpace(id)
        if "" == id {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "id is required"), nil
        }

        productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

        product, found, findErr := productService.FindById(runtimeInstance, id)
        if nil != findErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to load product", findErr), nil
        }

        if false == found {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found"), nil
        }

        categoryService := service.MustGetCategoryService(runtimeInstance.Context(), runtimeInstance.Scope())
        categories, categoriesErr := categoryService.List(runtimeInstance)
        if nil != categoriesErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to load categories", categoriesErr), nil
        }

        currencyService := service.MustGetCurrencyService(runtimeInstance.Context(), runtimeInstance.Scope())
        currencies, currenciesErr := currencyService.List(runtimeInstance)
        if nil != currenciesErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to load currencies", currenciesErr), nil
        }

        response := readResponse{
            Product:    mapProduct(product),
            Categories: category.MapCategories(categories),
            Currencies: currency.MapCurrencies(currencies),
        }

        converted, convertErr := convertedPriceFor(request, product, currencies)
        if nil != convertErr {
            var serverRefusal *conversionRefusal
            if true == errors.As(convertErr, &serverRefusal) {
                return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the price could not be converted", convertErr), nil
            }

            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, convertErr.Error()), nil
        }

        response.Converted = converted
        response.Views, response.DailyViews, response.ViewsWindowSeconds = recordedViews(runtimeInstance, productService, product.Id)

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, response), nil
    }
}

/* bound by the openapi descriptor in config; keep it exported */
type ProductResponse struct {
    Id          string  `json:"id"`
    Name        string  `json:"name"`
    Description string  `json:"description"`
    CategoryId  string  `json:"categoryId"`
    Price       float64 `json:"price"`
    CurrencyId  string  `json:"currencyId"`
    Stock       int64   `json:"stock"`
    HasPicture  bool    `json:"hasPicture"`
    CreatedAt   string  `json:"createdAt"`
    UpdatedAt   string  `json:"updatedAt"`
}

type readAllResponse []ProductResponse

type readResponse struct {
    Product    ProductResponse             `json:"product"`
    Categories []category.CategoryResponse `json:"categories"`
    Currencies []currency.CurrencyResponse `json:"currencies"`

    /* a pointer with omitempty, so a read that asked for no conversion carries no key */
    Converted *ConvertedPriceResponse `json:"converted,omitempty"`

    /* how many times the product has been read, this read included, in all and in the current window, and the window's span; all three absent when a counter could not be written */
    Views              *int64 `json:"views,omitempty"`
    DailyViews         *int64 `json:"dailyViews,omitempty"`
    ViewsWindowSeconds *int64 `json:"viewsWindowSeconds,omitempty"`
}

/* productViewRecorder is the part of the product service the read handler counts through */
type productViewRecorder interface {
    RecordView(runtimeInstance melodycontainercontract.Runtime, id string) (service.ProductViews, error)
    ViewsWindow() time.Duration
}

/* recordedViews counts the read and answers both counts with the window, or none of them when the cache refused: the counters are a hint, so their failure is journaled at warning and the product is still answered */
func recordedViews(runtimeInstance melodycontainercontract.Runtime, recorder productViewRecorder, productId string) (*int64, *int64, *int64) {
    views, recordErr := recorder.RecordView(runtimeInstance, productId)
    if nil != recordErr {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "the product view could not be counted",
            melodyexception.LogContext(recordErr, melodyexception.LogContextOptions{Extra: melodyexceptioncontract.Context{"productId": productId}}),
        )

        return nil, nil, nil
    }

    windowSeconds := int64(recorder.ViewsWindow() / time.Second)

    return &views.Total, &views.Daily, &windowSeconds
}

/* ConvertedPriceResponse is the product's price restated in the currency the caller named. RateAsOf is the older of the two quotes the conversion reads, the product's own currency and the one named, so the price is never presented as fresher than either. */
type ConvertedPriceResponse struct {
    CurrencyId string  `json:"currencyId"`
    Code       string  `json:"code"`
    Price      float64 `json:"price"`
    RateAsOf   string  `json:"rateAsOf"`
}

/* convertedPriceFor answers the conversion the caller asked for, or nothing when they asked for none. The parameter is read with StringAt, the first value, because the client chooses its shape and a repeated key answers like a single one. An unknown code is a 400, since the unconverted document would look like a successful conversion. */
func convertedPriceFor(
    request melodyhttpcontract.Request,
    product *entity.Product,
    currencies []*entity.Currency,
) (*ConvertedPriceResponse, error) {
    requestedCode, present, indexErr := melodybag.StringAt(request.Query(), convertedCurrencyQueryParameter, 0)
    if nil != indexErr {
        return nil, indexErr
    }

    if false == present || "" == strings.TrimSpace(requestedCode) {
        return nil, nil
    }

    target, found := service.FindCurrencyByCode(currencies, requestedCode)
    if false == found {
        return nil, fmt.Errorf("unknown currency code %q", requestedCode)
    }

    /* the two refusals below are the server's: the caller sent a code the catalogue carries, and the product's own row is quoted in a currency the catalogue lacks or against an unusable rate, so they are answered as a 500 with the cause journaled */
    source, sourceFound := currencyById(currencies, product.CurrencyId)
    if false == sourceFound {
        return nil, &conversionRefusal{cause: fmt.Errorf("the product is quoted in a currency the catalogue does not carry (%q)", product.CurrencyId)}
    }

    price, convertErr := service.ConvertAmount(product.Price, source, target)
    if nil != convertErr {
        return nil, &conversionRefusal{cause: convertErr}
    }

    rateAsOf := target.RateAsOf
    if true == source.RateAsOf.Before(rateAsOf) {
        rateAsOf = source.RateAsOf
    }

    return &ConvertedPriceResponse{
        CurrencyId: target.Id,
        Code:       target.Code,
        Price:      price,
        RateAsOf:   rateAsOf.UTC().Format(time.RFC3339),
    }, nil
}

/* conversionRefusal marks a refusal of the conversion that is the catalogue's fault, answered as a 500, while the caller's mistakes stay 400. */
type conversionRefusal struct {
    cause error
}

func (instance *conversionRefusal) Error() string {
    return instance.cause.Error()
}

func (instance *conversionRefusal) Unwrap() error {
    return instance.cause
}

func currencyById(currencies []*entity.Currency, currencyId string) (*entity.Currency, bool) {
    for _, currency := range currencies {
        if nil == currency {
            continue
        }

        if currencyId == currency.Id {
            return currency, true
        }
    }

    return nil, false
}

func mapProduct(product *entity.Product) ProductResponse {
    priceRounded := math.Round(product.Price*100.0) / 100.0

    return ProductResponse{
        Id:          product.Id,
        Name:        product.Name,
        Description: product.Description,
        CategoryId:  product.CategoryId,
        Price:       priceRounded,
        CurrencyId:  product.CurrencyId,
        Stock:       product.Stock,
        HasPicture:  "" != product.PictureKey,
        /* http.TimeFormat spells a literal GMT suffix, so the instant is converted to UTC first */
        CreatedAt: product.CreatedAt.UTC().Format(nethttp.TimeFormat),
        UpdatedAt: product.UpdatedAt.UTC().Format(nethttp.TimeFormat),
    }
}
