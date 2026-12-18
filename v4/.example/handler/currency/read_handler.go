package currency

import (
    nethttp "net/http"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type CurrencyList []CurrencyResponse

type CurrencyResponse struct {
    Id       string  `json:"id"`
    Code     string  `json:"code"`
    Name     string  `json:"name"`
    Rate     float64 `json:"rate"`
    RateAsOf string  `json:"rateAsOf"`
}

func ApiReadAllHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        currencyService := service.MustGetCurrencyService(runtimeInstance.Context(), runtimeInstance.Scope())

        /* the listing is the cached one the writes drop through the currency listeners */
        currencies, listErr := currencyService.List(runtimeInstance)
        if nil != listErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "failed to list currencies", listErr), nil
        }

        payload := CurrencyList(MapCurrencies(currencies))

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, payload), nil
    }
}

func MapCurrencies(currencies []*entity.Currency) []CurrencyResponse {
    payload := make([]CurrencyResponse, 0, len(currencies))

    for _, currency := range currencies {
        if nil == currency {
            continue
        }

        payload = append(payload, CurrencyResponse{
            Id:       currency.Id,
            Code:     currency.Code,
            Name:     currency.Name,
            Rate:     currency.Rate,
            RateAsOf: currency.RateAsOf.UTC().Format(time.RFC3339),
        })
    }

    return payload
}
