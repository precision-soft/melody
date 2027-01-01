package handler

import (
    nethttp "net/http"

    "github.com/precision-soft/melody/v4/.example/presenter"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func NotFoundHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        var response melodyhttpcontract.Response
        if true == melodyhttp.PrefersHtml(request) {
            response = presenter.HtmlError(runtimeInstance, request, nethttp.StatusNotFound, "not found")
        } else {
            response = presenter.ApiError(runtimeInstance, request, nethttp.StatusNotFound, "not found")
        }

        melodyhttp.AddVary(response, melodyhttp.HeaderAccept)

        return response, nil
    }
}
