package user

import (
    nethttp "net/http"

    "github.com/precision-soft/melody/v4/.example/page"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* bound by the openapi descriptor in config; keep it exported */
type CreateRequest struct {
    Username string   `json:"username"`
    Email    string   `json:"email"`
    Password string   `json:"password"`
    Roles    []string `json:"roles"`
}

func ListPageHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return page.Html(runtimeInstance, request, nethttp.StatusOK, page.UsersHtml), nil
    }
}

func UpdatePageHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return page.Html(runtimeInstance, request, nethttp.StatusOK, page.ProfileHtml), nil
    }
}

func CreatePageHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return page.Html(runtimeInstance, request, nethttp.StatusOK, page.ProfileHtml), nil
    }
}
