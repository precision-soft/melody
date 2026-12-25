package security

import (
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func NewLoginRedirectEntryPoint(loginPath string) melodysecuritycontract.EntryPoint {
    return &loginRedirectEntryPoint{
        loginPath: loginPath,
    }
}

type loginRedirectEntryPoint struct {
    loginPath string
}

func (instance *loginRedirectEntryPoint) Start(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
    var response melodyhttpcontract.Response = melodyhttp.JsonErrorResponse(
        401,
        "unauthorized",
    )
    if true == melodyhttp.PrefersHtml(request) {
        response = melodyhttp.RedirectFound(instance.loginPath)
    }

    melodyhttp.AddVary(response, melodyhttp.HeaderAccept)

    return response, nil
}

var _ melodysecuritycontract.EntryPoint = (*loginRedirectEntryPoint)(nil)
