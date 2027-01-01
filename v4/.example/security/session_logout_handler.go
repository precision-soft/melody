package security

import (
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewSessionLogoutHandler leaves the sign-out to the firewall's door, which ends the session and redirects to its target path. */
func NewSessionLogoutHandler() melodysecuritycontract.LogoutHandler {
    return &sessionLogoutHandler{}
}

type sessionLogoutHandler struct{}

func (instance *sessionLogoutHandler) Logout(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    input melodysecuritycontract.LogoutInput,
) (*melodysecuritycontract.LogoutResult, error) {
    if _, sessionErr := melodyhttp.RequestSession(request); nil != sessionErr {
        return nil, sessionErr
    }

    return &melodysecuritycontract.LogoutResult{}, nil
}

var _ melodysecuritycontract.LogoutHandler = (*sessionLogoutHandler)(nil)
