package page

import (
    "embed"
    "encoding/json"
    "errors"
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

/* ContentSecurityPolicy admits the two asset hosts the pages load from; 'unsafe-inline' stays while the pages carry inline style attributes and inline scripts holding templated data. */
const ContentSecurityPolicy = "default-src 'self'; script-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net; style-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com; font-src 'self' https://cdnjs.cloudflare.com; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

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
    htmlString, err := Load(fileName)
    if nil != err {
        return melodyhttp.JsonErrorResponse(nethttp.StatusInternalServerError, "failed to load page")
    }

    /* a page without its manifest still renders, since a page that fails to load is worse than one whose links fail, but the loss is journaled rather than carried to the browser in silence */
    routesJson, routesJsonErr := exampleurl.RoutesJsonFromRuntime(runtimeInstance)
    if nil != routesJsonErr {
        routesJson = exampleurl.EmptyRoutesJson
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "page rendered without its route manifest",
            melodyexception.LogContext(routesJsonErr, melodyexception.LogContextOptions{Extra: melodyloggingcontract.Context{"page": fileName}}),
        )
    }

    htmlString = strings.ReplaceAll(htmlString, "{{routes_json}}", escapeForSingleQuotedScript(routesJson))

    /* the viewer's roles, expanded through the hierarchy, decide which links a page offers (data-requires-role); they decide nothing the server allows, since every door a page hides keeps its own access rule */
    viewerJson, viewerJsonErr := json.Marshal(viewerPayload{Roles: examplesecurity.ViewerRoleList(runtimeInstance)})
    if nil != viewerJsonErr {
        viewerJson = []byte(`{"roles":[]}`)
    }

    htmlString = strings.ReplaceAll(htmlString, "{{viewer_json}}", escapeForSingleQuotedScript(string(viewerJson)))

    /* the socket target is generated from its route name like every other target a page reaches; a page that cannot generate it renders without one, its bell left disabled, and the loss is journaled */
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

/* escapeForSingleQuotedScript prepares a json document for a single-quoted JS string literal (JSON.parse('...')): a backslash or single quote in it must be escaped for that context or a crafted value would break out of the string; json.Marshal already escapes < > & and the line separators, so escaping \ and ' is sufficient (backslash first so the quote escape is not re-escaped). */
func escapeForSingleQuotedScript(jsonString string) string {
    jsonString = strings.ReplaceAll(jsonString, `\`, `\\`)

    return strings.ReplaceAll(jsonString, `'`, `\'`)
}
