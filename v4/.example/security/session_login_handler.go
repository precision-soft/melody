package security

import (
    "errors"
    "net/http"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/route"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewSessionLoginHandler is what the firewall's sign-in door runs once it authenticated the credentials. It writes the session of the token from the account the lookup reads, not from the token: the session carries the account's roles and the credential version of its password hash, which SessionTokenResolver checks on every later request. */
func NewSessionLoginHandler(lookupUser SessionUserLookup) melodysecuritycontract.LoginHandler {
    return &sessionLoginHandler{
        lookupUser: lookupUser,
    }
}

type sessionLoginHandler struct {
    lookupUser SessionUserLookup
}

func (instance *sessionLoginHandler) Login(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    input melodysecuritycontract.LoginInput,
) (*melodysecuritycontract.LoginResult, error) {
    sessionInstance, sessionErr := melodyhttp.RequestSession(request)
    if nil != sessionErr {
        return nil, sessionErr
    }

    if nil == input.Token || false == input.Token.IsAuthenticated() {
        return nil, errors.New("an authenticated token is required to open a session")
    }

    userIdentifier := input.Token.UserIdentifier()

    /* marked as the resolver marks it, so the door answers an account repository that cannot answer 503 with Retry-After */
    user, found, lookupErr := instance.lookupUser(runtimeInstance, userIdentifier)
    if nil != lookupErr {
        return nil, melodyexception.NewError(
            "the account a sign-in names could not be read",
            melodyexceptioncontract.Context{"userId": userIdentifier},
            melodyexception.MarkInfrastructureFailure(lookupErr),
        )
    }

    if false == found || nil == user || userIdentifier != user.Id || "" == user.Password || 0 == len(user.Roles) {
        /* the cause is journaled with the token's user; this door is unauthenticated, so the public message says nothing of it */
        return nil, melodyexception.NewHttpError(
            http.StatusInternalServerError,
            melodyexception.HttpErrorConfig{
                Message: "authentication failed",
                Cause:   melodyexception.NewError("the authenticated account is not available", map[string]any{"tokenUser": userIdentifier}, nil),
            },
        )
    }

    /* the door rotated the id before this handler ran, against session fixation; the session on the request is the one the response emits */
    rotatedSession := sessionInstance

    rotatedSession.Set(SessionKeySecurityUserId, userIdentifier)
    rotatedSession.Set(SessionKeySecurityRoles, append([]string{}, user.Roles...))
    rotatedSession.Set(SessionKeySecurityCredentialVersion, SessionCredentialVersion(user.Password))

    /* set on both branches, since the rotation carries the ttl of a remembered session this sign-in replaces; absent is the manager's ttl */
    var sessionTtl melodybound.Duration
    rememberMeValue, _ := request.Attributes().Get(RequestAttributeLoginRememberMe)
    if rememberMe, _ := rememberMeValue.(bool); true == rememberMe {
        sessionTtl = melodyconfig.ConfigMustFromRuntime(runtimeInstance).Http().SessionMaxTtl()
    }

    if ttlErr := melodyhttp.SetRequestSessionTtl(request, sessionTtl); nil != ttlErr {
        return nil, ttlErr
    }

    /* a landing page the router does not name is a wiring defect, answered as the failure it is rather than an empty redirect */
    redirectUrl, generateErr := melodyhttp.UrlGeneratorMustFromRuntime(runtimeInstance).GeneratePath(LandingPageName(user.Roles), melodyhttpcontract.PathOptions{})
    if nil != generateErr {
        return nil, generateErr
    }

    response := presenter.ApiSuccess(
        runtimeInstance,
        request,
        http.StatusOK,
        map[string]any{
            "redirectUrl": redirectUrl,
        },
    )

    return &melodysecuritycontract.LoginResult{
        Token:    input.Token,
        Response: response,
    }, nil
}

/* LandingPageName answers the page a sign-in lands on: the product list for a role that edits the catalogue, and the read-only catalogue every account holding ROLE_USER opens otherwise, so an account whose role opens no editing page is not sent to a refusal */
func LandingPageName(roleList []string) string {
    if true == HoldsRole(NewRoleHierarchy().ExpandRoles(roleList), entity.RoleEditor) {
        return route.ProductsListPageName
    }

    return route.CataloguePageName
}

var _ melodysecuritycontract.LoginHandler = (*sessionLoginHandler)(nil)
