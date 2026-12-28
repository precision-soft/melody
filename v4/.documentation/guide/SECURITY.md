# Sign in and permissions

Let users sign in with a password, keep them signed in with a session, and open some pages only to some roles.

Start from the application of [Installation and first application](INSTALLATION.md).

## Keep the users

Store a hash of the password, never the password. This guide keeps one user in memory, so that it stays short; a real application reads users from its [database](DATABASE.md).

```bash
go get golang.org/x/crypto/bcrypt
```

Create `account/user.go`:

```go
package account

import "golang.org/x/crypto/bcrypt"

const (
    RoleUser  = "ROLE_USER"
    RoleAdmin = "ROLE_ADMIN"
)

type User struct {
    Name         string
    PasswordHash []byte
    Roles        []string
}

type Users struct {
    byName      map[string]User
    unknownHash []byte
}

func NewUsers() (*Users, error) {
    hash, hashErr := bcrypt.GenerateFromPassword([]byte("tea-and-honey"), bcrypt.DefaultCost)
    if nil != hashErr {
        return nil, hashErr
    }

    unknownHash, unknownHashErr := bcrypt.GenerateFromPassword([]byte("nobody"), bcrypt.DefaultCost)
    if nil != unknownHashErr {
        return nil, unknownHashErr
    }

    return &Users{
        byName:      map[string]User{"ana": {Name: "ana", PasswordHash: hash, Roles: []string{RoleUser}}},
        unknownHash: unknownHash,
    }, nil
}

func (instance *Users) Find(name string) (User, bool) {
    user, found := instance.byName[name]

    return user, found
}

func (instance *Users) SignIn(name string, password string) (User, bool) {
    user, found := instance.byName[name]
    if false == found {
        /* the same work for an unknown name, so the time of the answer does not say which names exist */
        _ = bcrypt.CompareHashAndPassword(instance.unknownHash, []byte(password))

        return User{}, false
    }

    return user, nil == bcrypt.CompareHashAndPassword(user.PasswordHash, []byte(password))
}
```

## Check the password and write the session

Three small types do the work:

- the authenticator reads the name and the password and says who it is;
- the login handler writes the name in the session;
- the token resolver reads the session at every request and says who is signed in.

Create `account/login.go`:

```go
package account

import (
    nethttp "net/http"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const sessionKeyUser = "account.user"

type loginBody struct {
    Name     string `json:"name" validate:"notBlank"`
    Password string `json:"password" validate:"notBlank"`
}

type authenticator struct {
    users *Users
}

func (instance *authenticator) Supports(request melodyhttpcontract.Request) bool {
    return true
}

func (instance *authenticator) Authenticate(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
) (melodysecuritycontract.Token, error) {
    binder, isBinder := request.(interface{ BindJsonAndValidate(target any) error })
    if false == isBinder {
        return nil, melodyexception.BadRequest("the sign-in reads a JSON body")
    }

    var body loginBody
    if bodyErr := binder.BindJsonAndValidate(&body); nil != bodyErr {
        return nil, bodyErr
    }

    user, isUser := instance.users.SignIn(body.Name, body.Password)
    if false == isUser {
        return melodysecurity.NewAnonymousToken(), nil
    }

    return melodysecurity.NewAuthenticatedToken(user.Name, user.Roles, nil), nil
}

type loginHandler struct{}

func (instance *loginHandler) Login(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    input melodysecuritycontract.LoginInput,
) (*melodysecuritycontract.LoginResult, error) {
    session, sessionErr := melodyhttp.RequestSession(request)
    if nil != sessionErr {
        return nil, sessionErr
    }

    session.Set(sessionKeyUser, input.Token.UserIdentifier())

    response, responseErr := melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"name": input.Token.UserIdentifier()})
    if nil != responseErr {
        return nil, responseErr
    }

    return &melodysecuritycontract.LoginResult{Token: input.Token, Response: response}, nil
}

type logoutHandler struct{}

func (instance *logoutHandler) Logout(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    input melodysecuritycontract.LogoutInput,
) (*melodysecuritycontract.LogoutResult, error) {
    return &melodysecuritycontract.LogoutResult{}, nil
}

func sessionToken(users *Users) melodysecuritycontract.TokenResolver {
    return func(
        runtimeInstance melodycontainercontract.Runtime,
        request melodyhttpcontract.Request,
    ) (melodysecuritycontract.Token, error) {
        session, sessionErr := melodyhttp.RequestSession(request)
        if nil != sessionErr {
            return nil, sessionErr
        }

        name, _ := session.Get(sessionKeyUser).(string)
        user, found := users.Find(name)
        if false == found {
            return melodysecurity.NewAnonymousToken(), nil
        }

        return melodysecurity.NewAuthenticatedToken(user.Name, user.Roles, nil), nil
    }
}
```

The roles come from the user at every request, not from the session, so a role you take away is gone at the next request.

## Say who may open what

Create `account/module.go`:

```go
package account

import (
    nethttp "net/http"
    "time"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodyaccesscontrol "github.com/precision-soft/melody/v4/security/accesscontrol"
    melodysecurityconfig "github.com/precision-soft/melody/v4/security/config"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

type Module struct {
    users *Users
}

func NewModule(users *Users) *Module {
    return &Module{users: users}
}

func (instance *Module) Name() string {
    return "account"
}

func (instance *Module) Description() string {
    return "who signs in and what they may open"
}

func (instance *Module) RegisterSecurity(builder *melodysecurityconfig.Builder) {
    builder.SetGlobal(melodysecurityconfig.GlobalConfig{
        AccessControl: melodysecurity.NewAccessControl([]melodysecurity.AccessControlRule{
            allow(melodyaccesscontrol.NewExactRule, "/health", melodysecuritycontract.AttributePublicAccess),
            allow(melodyaccesscontrol.NewSegmentPrefixRule, "/admin", RoleAdmin),
            allow(melodyaccesscontrol.NewSegmentPrefixRule, "/", RoleUser),
        }),
        RoleHierarchy: melodysecurity.NewRoleHierarchy(map[string][]string{RoleAdmin: {RoleUser}}),
        AccessDecisionManager: melodysecurity.NewAccessDecisionManager(
            melodysecuritycontract.DecisionStrategyAffirmative,
            []melodysecuritycontract.Voter{melodysecurity.NewRoleVoter(melodysecurity.RoleVoterConfig{})},
            melodysecurity.AccessDecisionManagerConfig{},
        ),
        EntryPoint:          melodysecurity.NewJsonEntryPoint(melodysecurity.JsonEntryPointConfig{}),
        AccessDeniedHandler: melodysecurity.NewJsonAccessDeniedHandler(),
    })

    builder.AddFirewall(
        "main",
        melodysecurity.NewPathPrefixMatcher("/"),
        melodysecurity.NewResolverTokenSource(sessionToken(instance.users), melodysecurity.ResolverTokenSourceConfig{}),
        melodysecurityconfig.FirewallConfig{
            Login: melodysecurityconfig.LoginConfig{
                Path:          "/login",
                Handler:       &loginHandler{},
                Authenticator: &authenticator{users: instance.users},
                Limiter:       melodyhttpmiddleware.NewFixedWindowLimiter("login", 10, time.Minute, melodyhttpmiddleware.LimiterConfig{}),
            },
            Logout: melodysecurityconfig.LogoutConfig{Path: "/logout", Handler: &logoutHandler{}},
        },
    )
}

func allow(
    rule func(string, melodyaccesscontrol.RuleConfig) melodyaccesscontrol.Rule,
    path string,
    attribute string,
) melodyaccesscontrol.Rule {
    return rule(path, melodyaccesscontrol.RuleConfig{Attributes: []string{attribute}})
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    options := func(name string) melodyhttpcontract.RouteOptions {
        return melodyhttpcontract.RouteOptions{Name: name, Methods: []string{nethttp.MethodGet}}
    }

    kernelInstance.HttpRouter().Handle("/account", showAccount, options("account"))
    kernelInstance.HttpRouter().Handle("/admin", showAccount, options("admin"))
}

func showAccount(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    securityContext, _ := melodysecurity.SecurityContextFromRuntime(runtimeInstance)

    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"name": securityContext.Token().UserIdentifier()})
}
```

- The rules are read from top to bottom and the first one that matches the path decides. The last rule closes everything else, so a page you forget is closed, not open.
- `RoleHierarchy` says that an admin is also a user.
- `Limiter` allows 10 sign-in attempts per minute from one address.

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/account"
    "github.com/precision-soft/melody/v4/application"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func main() {
    ctx, stop := application.NewSignalContext()
    defer stop()

    newApplication(ctx, application.ApplicationConfig{}).Run()
}

func newApplication(ctx context.Context, applicationConfig application.ApplicationConfig) *application.Application {
    users, usersErr := account.NewUsers()
    if nil != usersErr {
        panic(usersErr)
    }

    app := application.NewApplication(ctx, applicationConfig)

    app.RegisterModule(account.NewModule(users))

    app.RegisterHttpRoute(
        "/health",
        healthHandler,
        melodyhttpcontract.RouteOptions{Name: "health", Methods: []string{nethttp.MethodGet}},
    )

    return app
}

func healthHandler(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"status": "ok"})
}
```

## Try it

```bash
go mod tidy
go run .
```

In a second terminal. `-c` saves the session cookie and `-b` sends it back:

```bash
curl http://localhost:8080/account
curl -c cookies.txt -H 'Content-Type: application/json' -d '{"name":"ana","password":"tea-and-honey"}' http://localhost:8080/login
curl -b cookies.txt http://localhost:8080/account
curl -b cookies.txt http://localhost:8080/admin
```

The answers are, in order, `401`, the name of the user, the name again, and `403`, because `ana` is not an admin.

Sign out:

```bash
curl -i -b cookies.txt -X POST -H 'Origin: http://localhost:8080' http://localhost:8080/logout
```

A signed-in request that changes something must say which site it comes from, so that another site cannot act in the name of your user. A browser sends the `Origin` header by itself; with `curl` you write it. It must be the address you call, with its scheme, host and port. With another address the answer is `403` and `cross-site request refused`; without the header, `403` and `csrf token refused`.

## Test it

Create `account_test.go`:

```go
package main

import (
    nethttp "net/http"
    "net/http/httptest"
    "testing"
)

func TestAccount(t *testing.T) {
    handler := newTestHandler(t)

    if refused := send(handler, nethttp.MethodPost, "/login", `{"name":"ana","password":"wrong"}`); nethttp.StatusUnauthorized != refused.Code {
        t.Fatalf("expected a wrong password refused, got %d: %s", refused.Code, refused.Body.String())
    }

    signedIn := send(handler, nethttp.MethodPost, "/login", `{"name":"ana","password":"tea-and-honey"}`)
    if nethttp.StatusOK != signedIn.Code {
        t.Fatalf("expected the sign-in to succeed, got %d: %s", signedIn.Code, signedIn.Body.String())
    }

    cookies := signedIn.Result().Cookies()

    for _, step := range []struct {
        name    string
        method  string
        path    string
        origin  string
        cookies []*nethttp.Cookie
        status  int
    }{
        {"a public page", nethttp.MethodGet, "/health", "", nil, nethttp.StatusOK},
        {"a visitor", nethttp.MethodGet, "/account", "", nil, nethttp.StatusUnauthorized},
        {"a user", nethttp.MethodGet, "/account", "", cookies, nethttp.StatusOK},
        {"a user on an admin page", nethttp.MethodGet, "/admin", "", cookies, nethttp.StatusForbidden},
        {"a page nobody wrote a rule for", nethttp.MethodGet, "/forgotten", "", nil, nethttp.StatusUnauthorized},
        {"another site signs the user out", nethttp.MethodPost, "/logout", "http://other.example", cookies, nethttp.StatusForbidden},
        {"the user is still signed in", nethttp.MethodGet, "/account", "", cookies, nethttp.StatusOK},
        {"the user signs out", nethttp.MethodPost, "/logout", "http://example.com", cookies, nethttp.StatusNoContent},
        {"the old session is gone", nethttp.MethodGet, "/account", "", cookies, nethttp.StatusUnauthorized},
    } {
        t.Run(step.name, func(t *testing.T) {
            request := httptest.NewRequest(step.method, step.path, nil)
            request.Header.Set("Accept", "application/json")
            if "" != step.origin {
                request.Header.Set("Origin", step.origin)
            }
            for _, cookie := range step.cookies {
                request.AddCookie(cookie)
            }

            answer := httptest.NewRecorder()
            handler.ServeHTTP(answer, request)

            if step.status != answer.Code {
                t.Fatalf("expected status %d, got %d: %s", step.status, answer.Code, answer.Body.String())
            }
        })
    }
}
```

## Next

- Sessions are kept in memory, so they are lost at a restart and are not shared between instances. [SESSION.md](../package/SESSION.md) shows how to keep them in files or in Redis.
- [SECURITY.md](../package/SECURITY.md) covers bearer tokens for APIs, API keys, a second factor and CSRF tokens.
