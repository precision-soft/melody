package page

import (
    "embed"
    "encoding/json"
    "errors"
    "html"
    nethttp "net/http"
    "strings"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    exampleroute "github.com/precision-soft/melody/v4/.example/route"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    exampleurl "github.com/precision-soft/melody/v4/.example/url"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

const LoginHtml = "login.html"
const CatalogueHtml = "catalogue.html"
const ProductsListHtml = "product_list.html"
const ProductsDetailsHtml = "product_detail.html"
const ProfileHtml = "profile.html"
const UsersHtml = "users.html"
const TwoFactorHtml = "two_factor.html"

/* 'unsafe-inline' stays while the pages carry inline styles and scripts holding templated data */
const ContentSecurityPolicy = "default-src 'self'; script-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net/npm/jquery@3.7.1/ https://cdn.jsdelivr.net/npm/bootstrap@5.3.8/; style-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net/npm/bootstrap@5.3.8/ https://cdnjs.cloudflare.com/ajax/libs/font-awesome/6.5.2/; font-src 'self' https://cdnjs.cloudflare.com/ajax/libs/font-awesome/6.5.2/; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

var ErrPageNotFound = errors.New("page not found")

//go:embed *.html
var pages embed.FS

const csrfTokenPlaceholder = "{{csrf_token}}"

const websocketPathPlaceholder = "{{websocket_path}}"

func Load(fileName string) (string, error) {
    content, err := pages.ReadFile(fileName)
    if nil != err {
        return "", ErrPageNotFound
    }

    return string(content), nil
}

func Html(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, statusCode int, fileName string) melodyhttpcontract.Response {
    return HtmlWith(runtimeInstance, request, statusCode, fileName, nil)
}

func HtmlWith(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, statusCode int, fileName string, textList map[string]string) melodyhttpcontract.Response {
    htmlString, err := Load(fileName)
    if nil != err {
        return melodyhttp.JsonErrorResponse(nethttp.StatusInternalServerError, "failed to load page")
    }

    htmlString = placeholderReplacer(textList).Replace(htmlString)

    /* a page without its manifest still renders, the loss journaled */
    routesJson, routesJsonErr := exampleurl.RoutesJsonFromRuntime(runtimeInstance)
    if nil != routesJsonErr {
        routesJson = exampleurl.EmptyRoutesJson
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "page rendered without its route manifest",
            melodyexception.LogContext(routesJsonErr, melodyexception.LogContextOptions{Extra: melodyloggingcontract.Context{"page": fileName}}),
        )
    }

    htmlString = strings.ReplaceAll(htmlString, "{{routes_json}}", escapeForSingleQuotedScript(routesJson))

    /* the roles decide which links a page offers, nothing the server allows */
    viewerJson, viewerJsonErr := json.Marshal(viewerPayload{Roles: examplesecurity.ViewerRoleList(runtimeInstance)})
    if nil != viewerJsonErr {
        viewerJson = []byte(`{"roles":[]}`)
    }

    htmlString = strings.ReplaceAll(htmlString, "{{viewer_json}}", escapeForSingleQuotedScript(string(viewerJson)))

    /* without a socket target the page renders its bell disabled */
    if true == strings.Contains(htmlString, websocketPathPlaceholder) {
        websocketPath, websocketPathErr := generatedWebsocketPath(runtimeInstance)
        if nil != websocketPathErr {
            websocketPath = ""
            examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
                "page rendered without its websocket path",
                melodyexception.LogContext(websocketPathErr, melodyexception.LogContextOptions{Extra: melodyloggingcontract.Context{"page": fileName}}),
            )
        }

        htmlString = strings.ReplaceAll(htmlString, websocketPathPlaceholder, escapeForSingleQuotedScript(websocketPath))
    }

    /* only a page that carries the placeholder issues the secret: the login page must not write one into an anonymous session */
    if true == strings.Contains(htmlString, csrfTokenPlaceholder) {
        csrfToken, csrfTokenErr := melodyhttp.CsrfToken(request)
        if nil != csrfTokenErr {
            csrfToken = ""
            examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
                "page rendered without its csrf token",
                melodyexception.LogContext(csrfTokenErr, melodyexception.LogContextOptions{Extra: melodyloggingcontract.Context{"page": fileName}}),
            )
        }

        htmlString = strings.ReplaceAll(htmlString, csrfTokenPlaceholder, csrfToken)
    }

    return melodyhttp.HtmlResponse(statusCode, htmlString)
}

/* one pass, so an inserted text is never searched again, and its braces escaped, so no later placeholder matches inside it */
func placeholderReplacer(textList map[string]string) *strings.Replacer {
    pairList := make([]string, 0, 2*len(textList))
    for name, text := range textList {
        pairList = append(pairList, "{{"+name+"}}", strings.ReplaceAll(html.EscapeString(text), "{", "&#123;"))
    }

    return strings.NewReplacer(pairList...)
}

func generatedWebsocketPath(runtimeInstance melodycontainercontract.Runtime) (string, error) {
    urlGenerator, resolveErr := melodyruntime.FromRuntime[melodyhttpcontract.UrlGenerator](runtimeInstance, melodyhttp.ServiceUrlGenerator)
    if nil != resolveErr {
        return "", resolveErr
    }

    return urlGenerator.GeneratePath(exampleroute.WebsocketName, melodyhttpcontract.PathOptions{})
}

type viewerPayload struct {
    Roles []string `json:"roles"`
}

/* json.Marshal already escapes < > & and the line separators; the backslash goes first so the quote escape is not doubled */
func escapeForSingleQuotedScript(jsonString string) string {
    jsonString = strings.ReplaceAll(jsonString, `\`, `\\`)

    return strings.ReplaceAll(jsonString, `'`, `\'`)
}
