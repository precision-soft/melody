package security

import (
    "github.com/precision-soft/melody/v4/.example/entity"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* the request attributes the sign-in door hands its authenticators: the credentials it parsed from its body, and the account the password authenticator accepted */
const (
    RequestAttributeLoginUsername = "example.login.username"
    RequestAttributeLoginPassword = "example.login.password"
    RequestAttributeLoginAccount  = "example.login.account"

    /* RequestAttributeLoginRememberMe is the sign-in's "remember me" box: the session handler gives the session the deployment's MELODY_HTTP_SESSION_MAX_TTL */
    RequestAttributeLoginRememberMe = "example.login.remember_me"
)

/* PasswordCheck answers the account a username and password name, and false for a pair it refuses; an error is a failure to decide, never a refusal, and the authenticator returns it marked with exception.MarkInfrastructureFailure, so the door answers 503 with Retry-After. */
type PasswordCheck func(runtimeInstance melodycontainercontract.Runtime, username string, password string) (*entity.User, bool, error)

/* NewPasswordAuthenticator is the first factor of the sign-in. It reads the credentials the door set as request attributes, never the body the door already consumed, and publishes the account it accepted on the request, so the door writes the session without reading the account a second time. */
func NewPasswordAuthenticator(check PasswordCheck) *PasswordAuthenticator {
    return &PasswordAuthenticator{check: check}
}

type PasswordAuthenticator struct {
    check PasswordCheck
}

func (instance *PasswordAuthenticator) Supports(request melodyhttpcontract.Request) bool {
    username, password := loginCredentials(request)

    return "" != username && "" != password
}

func (instance *PasswordAuthenticator) Authenticate(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (melodysecuritycontract.Token, error) {
    username, password := loginCredentials(request)

    account, accepted, checkErr := instance.check(runtimeInstance, username, password)
    if nil != checkErr {
        return nil, exception.MarkInfrastructureFailure(checkErr)
    }

    if false == accepted || nil == account {
        return melodysecurity.NewAnonymousToken(), nil
    }

    request.Attributes().Set(RequestAttributeLoginAccount, account)

    return melodysecurity.NewAuthenticatedToken(account.Id, append([]string{}, account.Roles...), nil), nil
}

/* LoginAccount answers the account the password authenticator accepted on this request. */
func LoginAccount(request melodyhttpcontract.Request) (*entity.User, bool) {
    value, exists := request.Attributes().Get(RequestAttributeLoginAccount)
    if false == exists {
        return nil, false
    }

    account, isAccount := value.(*entity.User)
    if false == isAccount || nil == account {
        return nil, false
    }

    return account, true
}

func loginCredentials(request melodyhttpcontract.Request) (string, string) {
    attributes := request.Attributes()
    if nil == attributes {
        return "", ""
    }

    return attributeString(attributes.Get(RequestAttributeLoginUsername)), attributeString(attributes.Get(RequestAttributeLoginPassword))
}

func attributeString(value any, exists bool) string {
    if false == exists {
        return ""
    }

    text, isText := value.(string)
    if false == isText {
        return ""
    }

    return text
}

var _ melodysecuritycontract.Authenticator = (*PasswordAuthenticator)(nil)
