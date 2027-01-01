package security

import (
    "encoding/json"
    "errors"
    "io"
    "mime"
    nethttp "net/http"
    "strings"
    "time"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

type LoginChain interface {
    Authenticate(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (melodysecuritycontract.Token, error)
}

type LoginDoorAuthenticator struct {
    chain LoginChain
}

func (instance *LoginDoorAuthenticator) Bind(chain LoginChain) {
    instance.chain = chain
}

func (instance *LoginDoorAuthenticator) Supports(request melodyhttpcontract.Request) bool {
    return true
}

/* json only: a cross-site form can post urlencoded, multipart or text/plain, never json */
func (instance *LoginDoorAuthenticator) Authenticate(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (melodysecuritycontract.Token, error) {
    type loginBody struct {
        Username   string `json:"username"`
        Password   string `json:"password"`
        RememberMe bool   `json:"rememberMe"`
    }

    httpRequest := request.HttpRequest()

    mediaType, _, mediaTypeErr := mime.ParseMediaType(httpRequest.Header.Get("Content-Type"))
    if nil != mediaTypeErr || "application/json" != mediaType {
        return nil, melodyexception.NewHttpException(nethttp.StatusUnsupportedMediaType, "the sign-in reads application/json")
    }

    var body loginBody

    decoder := json.NewDecoder(httpRequest.Body)
    decoderErr := decoder.Decode(&body)
    if nil == decoderErr {
        if trailingErr := decoder.Decode(&struct{}{}); io.EOF != trailingErr {
            decoderErr = trailingErr
            if nil == decoderErr {
                decoderErr = errors.New("the body carries data after its json value")
            }
        }
    }

    if nil != decoderErr {
        var maxBytesErr *nethttp.MaxBytesError
        if true == errors.As(decoderErr, &maxBytesErr) {
            return nil, melodyexception.NewHttpException(nethttp.StatusRequestEntityTooLarge, "payload too large")
        }

        return nil, melodyexception.NewHttpError(nethttp.StatusBadRequest, melodyexception.HttpErrorConfig{Message: "invalid json", Cause: decoderErr})
    }

    username := strings.TrimSpace(body.Username)
    password := strings.TrimSpace(body.Password)

    if "" == username || "" == password {
        return nil, melodyexception.NewHttpException(nethttp.StatusBadRequest, "invalid credentials input")
    }

    /* bcrypt reads only the first 72 bytes, so an over-long credential is refused as wrong before the lookup */
    if PasswordMaximumBytes < len(password) || UsernameMaximumBytes < len(strings.ToLower(username)) {
        return melodysecurity.NewAnonymousToken(), nil
    }

    request.Attributes().Set(RequestAttributeLoginUsername, username)
    request.Attributes().Set(RequestAttributeLoginPassword, password)
    request.Attributes().Set(RequestAttributeLoginRememberMe, body.RememberMe)

    token, authenticationErr := instance.chain.Authenticate(runtimeInstance, request)

    request.Attributes().Remove(RequestAttributeLoginPassword)

    if nil == authenticationErr {
        return token, nil
    }

    var spentErr *SecondFactorBudgetSpentError
    if true == errors.As(authenticationErr, &spentErr) {
        return nil, chainRefusal(nethttp.StatusTooManyRequests, "too many attempts", authenticationErr, spentErr.RetryAfter)
    }

    var accountSpentErr *AccountSignInBudgetSpentError
    if true == errors.As(authenticationErr, &accountSpentErr) {
        return nil, chainRefusal(nethttp.StatusTooManyRequests, "too many attempts", authenticationErr, accountSpentErr.RetryAfter)
    }

    if true == melodyexception.IsInfrastructureFailure(authenticationErr) {
        return nil, authenticationErr
    }

    return nil, chainRefusal(nethttp.StatusInternalServerError, "authentication failed", authenticationErr, 0)
}

func chainRefusal(statusCode int, message string, causeErr error, retryAfter time.Duration) error {
    refusal := melodyexception.NewHttpError(statusCode, melodyexception.HttpErrorConfig{Message: message, Cause: causeErr, RetryAfter: retryAfter})

    if true == melodyexception.IsAlreadyLogged(causeErr) {
        refusal.MarkAsLogged()
    }

    return refusal
}

var _ melodysecuritycontract.Authenticator = (*LoginDoorAuthenticator)(nil)
