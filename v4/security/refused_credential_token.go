package security

import (
    "strings"

    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewRefusedCredentialToken answers the token of a bearer credential that was presented and refused by its checks. */
func NewRefusedCredentialToken() *RefusedCredentialToken {
    return &RefusedCredentialToken{}
}

type RefusedCredentialToken struct {
}

func (instance *RefusedCredentialToken) IsAuthenticated() bool {
    return false
}

func (instance *RefusedCredentialToken) UserIdentifier() string {
    return ""
}

func (instance *RefusedCredentialToken) Roles() []string {
    return []string{}
}

func (instance *RefusedCredentialToken) Scope() map[string]any {
    return map[string]any{}
}

func (instance *RefusedCredentialToken) Attributes() map[string]any {
    return map[string]any{}
}

func (instance *RefusedCredentialToken) CredentialRefused() bool {
    return true
}

/* IsCredentialRefused answers whether the token says its checks refused a presented credential; a nil or typed-nil token answers false. */
func IsCredentialRefused(token securitycontract.Token) bool {
    if true == internal.IsNilInterface(token) {
        return false
    }

    refused, isRefused := token.(securitycontract.CredentialRefused)

    return true == isRefused && true == refused.CredentialRefused()
}

/* invalidTokenChallenge adds the RFC 6750 invalid_token error to a challenge made of one Bearer challenge that carries no error; any other value, a second challenge, another scheme or an error already named, is answered unchanged, since the parameter would belong to the wrong challenge or name two errors */
func invalidTokenChallenge(challenge string) string {
    scheme, parameters, _ := strings.Cut(challenge, " ")
    if false == strings.EqualFold("Bearer", scheme) {
        return challenge
    }

    parameterNames, isParameterList := challengeParameterNames(parameters)
    if false == isParameterList {
        return challenge
    }

    for _, parameterName := range parameterNames {
        if true == strings.EqualFold("error", parameterName) {
            return challenge
        }
    }

    if 0 == len(parameterNames) {
        return scheme + ` error="invalid_token"`
    }

    return strings.TrimRight(challenge, ", \t") + `, error="invalid_token"`
}

/* challengeParameterNames answers the names of a comma-separated list of name=value parameters, value a token or a quoted string; false when an element is anything else, such as a second challenge's scheme or an unterminated quote */
func challengeParameterNames(parameters string) ([]string, bool) {
    var elements []string
    elementStart := 0
    isQuoted := false
    for index := 0; index < len(parameters); index++ {
        switch character := parameters[index]; {
        case true == isQuoted && '\\' == character:
            index++
        case '"' == character:
            isQuoted = false == isQuoted
        case false == isQuoted && ',' == character:
            elements = append(elements, parameters[elementStart:index])
            elementStart = index + 1
        }
    }

    elements = append(elements, parameters[elementStart:])

    parameterNames := make([]string, 0, len(elements))
    for _, element := range elements {
        element = strings.Trim(element, " \t")
        if "" == element {
            continue
        }

        name, value, _ := strings.Cut(element, "=")
        name = strings.TrimRight(name, " \t")
        value = strings.TrimLeft(value, " \t")
        if false == isHttpToken(name) {
            return nil, false
        }

        if false == isQuotedString(value) && false == isHttpToken(value) {
            return nil, false
        }

        parameterNames = append(parameterNames, name)
    }

    return parameterNames, true
}

/* isQuotedString reports whether the value is one RFC 9110 quoted string, its closing quote the last character */
func isQuotedString(value string) bool {
    if 2 > len(value) || '"' != value[0] {
        return false
    }

    for index := 1; index < len(value); index++ {
        switch value[index] {
        case '\\':
            index++
        case '"':
            return len(value)-1 == index
        }
    }

    return false
}

/* anonymousChallenge is the challenge of a 401 refusing the token: the firewall's, with invalid_token when its checks refused a presented bearer credential */
func anonymousChallenge(challenge string, token securitycontract.Token) string {
    if true == IsCredentialRefused(token) {
        return invalidTokenChallenge(challenge)
    }

    return challenge
}

var _ securitycontract.Token = (*RefusedCredentialToken)(nil)
var _ securitycontract.CredentialRefused = (*RefusedCredentialToken)(nil)
