package security

import (
    "html"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewDefaultAccessDeniedHandler answers a refusal of the session firewall. */
func NewDefaultAccessDeniedHandler(homePath string, logoutPath string) melodysecuritycontract.AccessDeniedHandler {
    return &defaultAccessDeniedHandler{
        homePath:   homePath,
        logoutPath: logoutPath,
    }
}

type defaultAccessDeniedHandler struct {
    homePath   string
    logoutPath string
}

func (instance *defaultAccessDeniedHandler) Handle(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, decisionErr error) (melodyhttpcontract.Response, error) {
    if true == melodyhttp.PrefersHtml(request) {
        /* the logout door checks the csrf token like any other form, so a client sending no Origin still signs out from here */
        csrfToken, csrfTokenErr := melodyhttp.CsrfToken(request)
        if nil != csrfTokenErr {
            csrfToken = ""
            examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
                "access denied page rendered without its csrf token",
                melodyexception.LogContext(csrfTokenErr, melodyexception.LogContextOptions{}),
            )
        }

        return melodyhttp.HtmlResponse(
            403,
            accessDeniedPage(instance.homePath, instance.logoutPath, csrfToken),
        ), nil
    }

    return melodyhttp.JsonErrorResponse(
        403,
        "forbidden",
    ), nil
}

func accessDeniedPage(homePath string, logoutPath string, csrfToken string) string {
    return `<!doctype html>
<html lang="en">
<head>
    <meta charset="utf-8"/>
    <meta content="width=device-width, initial-scale=1" name="viewport"/>
    <link href="https://cdn.jsdelivr.net/npm/bootstrap@5.3.8/dist/css/bootstrap.min.css" integrity="sha384-sRIl4kxILFvY47J16cr9ZwB07vP4J8+LH7qKQnuqkuIAvNWLzeN8tE5YBujZqJLB" crossorigin="anonymous" rel="stylesheet"/>
    <title>Forbidden</title>
</head>
<body class="bg-light">
<div class="container py-5">
    <div class="row justify-content-center">
        <div class="col-md-8 col-lg-6">
            <div class="card shadow-sm">
                <div class="card-body p-4">
                    <h1 class="h3 mb-2">Forbidden</h1>
                    <p class="text-muted mb-4">Your account is signed in, but its role does not open this page.</p>
                    <div class="d-flex flex-wrap gap-2">
                        <a class="btn btn-outline-secondary" href="javascript:history.back()">Back</a>
                        <a class="btn btn-outline-secondary" href="` + html.EscapeString(homePath) + `">Home</a>
                        <form method="post" action="` + html.EscapeString(logoutPath) + `" class="d-inline"><input name="` + melodyhttp.DefaultCsrfFieldName + `" type="hidden" value="` + html.EscapeString(csrfToken) + `"/><button class="btn btn-primary" type="submit">Log out</button></form>
                    </div>
                </div>
            </div>
        </div>
    </div>
</div>
</body>
</html>`
}

var _ melodysecuritycontract.AccessDeniedHandler = (*defaultAccessDeniedHandler)(nil)
