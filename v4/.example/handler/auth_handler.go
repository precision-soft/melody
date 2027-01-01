package handler

import (
    nethttp "net/http"

    "github.com/precision-soft/melody/v4/.example/page"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

const (
    /* LoginSeededCredentialsHint names the accounts development seeds; outside development none is seeded and the page names none */
    LoginSeededCredentialsHint = "Seeded accounts: admin / admin, editor / editor, user / user"

    loginSeededCredentialsPlaceholder = "seeded_credentials"
)

/* LoginPageHandler serves the sign-in page; the firewall serves the POST it sends, on its own door (see config/security.go). */
func LoginPageHandler(seededCredentialsHint string) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return page.HtmlWith(runtimeInstance, request, nethttp.StatusOK, page.LoginHtml, map[string]string{loginSeededCredentialsPlaceholder: seededCredentialsHint}), nil
    }
}
