package accesstoken

import (
    "crypto/rand"
    "encoding/base64"
    nethttp "net/http"
    "time"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/presenter"
    "github.com/precision-soft/melody/v4/.example/repository"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const accessTokenLifetime = time.Hour

type IssueRequest struct {
    DeviceIdentifier string `json:"deviceIdentifier"`
}

type IssuedToken struct {
    Token            string    `json:"token"`
    DeviceIdentifier string    `json:"deviceIdentifier"`
    IssuedAt         time.Time `json:"issuedAt"`
}

type Revocation struct {
    UserIdentifier   string                                      `json:"userIdentifier"`
    DeviceIdentifier string                                      `json:"deviceIdentifier,omitempty"`
    Generation       melodysecuritycontract.RevocationGeneration `json:"generation"`
}

type RevokeDeviceRequest struct {
    DeviceIdentifier string `json:"deviceIdentifier"`
}

type RevokeUserRequest struct {
    UserIdentifier string `json:"userIdentifier"`
}

func Issue(deviceIdentifierMaximumBytes int) func(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body IssueRequest) (melodyhttpcontract.Response, error) {
    return func(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body IssueRequest) (melodyhttpcontract.Response, error) {
        principal, exists := examplesecurity.TokenFromRuntime(runtimeInstance)
        if false == exists {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "unauthorized"), nil
        }

        if false == examplesecurity.ValidDeviceIdentifier(body.DeviceIdentifier, deviceIdentifierMaximumBytes) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, deviceIdentifierRefusal(deviceIdentifierMaximumBytes)), nil
        }
        store, bindErr := examplesecurity.TokenStoreFromRuntime(runtimeInstance)
        if nil != bindErr {
            return nil, bindErr
        }

        tokenString, tokenErr := newOpaqueToken()
        if nil != tokenErr {
            return nil, tokenErr
        }

        if putErr := store.Put(
            tokenString,
            melodysecuritycontract.Claims{
                UserIdentifier:   principal.UserIdentifier(),
                Roles:            principal.Roles(),
                DeviceIdentifier: body.DeviceIdentifier,
            },
            bound.Of(accessTokenLifetime),
        ); nil != putErr {
            return nil, putErr
        }

        /* a deletion between the session's resolution and the write released the tokens before this one existed */
        account, accountFound, accountErr := repository.MustGetUserRepository(runtimeInstance.Context(), runtimeInstance.Scope()).FindById(runtimeInstance, principal.UserIdentifier())
        if nil != accountErr {
            withdrawMintedToken(store, tokenString)

            return nil, accountErr
        }

        if false == accountFound || nil == account {
            withdrawMintedToken(store, tokenString)

            return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "unauthorized"), nil
        }

        stored, found, lookupErr := store.Lookup(tokenString)
        if nil != lookupErr {
            withdrawMintedToken(store, tokenString)

            return nil, lookupErr
        }

        if false == found {
            withdrawMintedToken(store, tokenString)

            return presenter.ApiError(runtimeInstance, request, nethttp.StatusInternalServerError, "the minted token did not resolve"), nil
        }

        /* a minted credential keeps a record of its minter */
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Info(
            "an access token was issued to a device",
            map[string]any{"userIdentifier": principal.UserIdentifier(), "deviceIdentifier": stored.DeviceIdentifier, "actor": service.ActorFromRuntime(runtimeInstance)},
        )

        return melodyhttp.JsonResponse(nethttp.StatusCreated, IssuedToken{
            Token:            tokenString,
            DeviceIdentifier: stored.DeviceIdentifier,
            IssuedAt:         stored.IssuedAt,
        })
    }
}

/* held to the ceiling rather than the configured bound, so a token issued before the bound was lowered stays revocable */
func RevokeDevice(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body RevokeDeviceRequest) (melodyhttpcontract.Response, error) {
    token, exists := examplesecurity.TokenFromRuntime(runtimeInstance)
    if false == exists {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "unauthorized"), nil
    }

    if false == examplesecurity.ValidDeviceIdentifier(body.DeviceIdentifier, DeviceIdentifierMaximumBytesCeiling) {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, deviceIdentifierRefusal(DeviceIdentifierMaximumBytesCeiling)), nil
    }

    userIdentifier := token.UserIdentifier()

    response, revokeErr := revokeAll(runtimeInstance, userIdentifier, body.DeviceIdentifier)
    if nil == revokeErr {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "the access tokens of a device were revoked",
            map[string]any{"userIdentifier": userIdentifier, "deviceIdentifier": body.DeviceIdentifier, "actor": service.ActorFromRuntime(runtimeInstance)},
        )
    }

    return response, revokeErr
}

func RevokeUser(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body RevokeUserRequest) (melodyhttpcontract.Response, error) {
    if "" == body.UserIdentifier {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "userIdentifier is required"), nil
    }

    if false == service.CacheSafeIdentifier(body.UserIdentifier) {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "userIdentifier names no account"), nil
    }

    /* a counter is kept for every identifier revoked, so one no account ever held is refused before the store keeps it; a deleted account is admitted, its tokens outliving a deletion whose revocation failed */
    userRepository := repository.MustGetUserRepository(runtimeInstance.Context(), runtimeInstance.Scope())
    account, accountFound, accountErr := userRepository.FindById(runtimeInstance, body.UserIdentifier)
    if nil != accountErr {
        return nil, accountErr
    }

    /* the counter is raised under the spelling every token carries, so a row a collation matched under another spelling names no account */
    if true == accountFound && (nil == account || body.UserIdentifier != account.Id) {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "userIdentifier names no account"), nil
    }

    accountDeleted := false
    if false == accountFound {
        deleted, deletedErr := userRepository.DeletedAccountRecorded(runtimeInstance, body.UserIdentifier)
        if nil != deletedErr {
            return nil, deletedErr
        }

        if false == deleted {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "userIdentifier names no account"), nil
        }

        accountDeleted = true
    }

    response, revokeErr := revokeAll(runtimeInstance, body.UserIdentifier, "")
    if nil == revokeErr {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "every access token of an account was revoked",
            map[string]any{"userIdentifier": body.UserIdentifier, "accountDeleted": accountDeleted, "actor": service.ActorFromRuntime(runtimeInstance)},
        )
    }

    return response, revokeErr
}

func revokeAll(
    runtimeInstance melodycontainercontract.Runtime,
    userIdentifier string,
    deviceIdentifier string,
) (melodyhttpcontract.Response, error) {
    /* detached from the request's cancellation, so a client that hangs up cannot leave the Revocation undone */
    store, bindErr := examplesecurity.TokenStoreFromRuntime(examplesecurity.DetachedRuntime(runtimeInstance))
    if nil != bindErr {
        return nil, bindErr
    }

    generation, revokeErr := store.RevokeAll(userIdentifier, melodysecuritycontract.RevocationOptions{DeviceIdentifier: deviceIdentifier})
    if nil != revokeErr {
        return nil, revokeErr
    }

    return melodyhttp.JsonResponse(nethttp.StatusOK, Revocation{
        UserIdentifier:   userIdentifier,
        DeviceIdentifier: deviceIdentifier,
        Generation:       generation,
    })
}

/* detached from the request's cancellation, so a client that hung up cannot leave the minted token live */
func withdrawMintedToken(
    store melodysecurity.BoundTokenStore,
    tokenString string,
) {
    runtimeInstance := store.Runtime()
    if deleteErr := melodysecurity.TokenStoreFor(examplesecurity.DetachedRuntime(runtimeInstance), store.TokenStore()).Delete(tokenString); nil != deleteErr {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Error(
            "a minted access token could not be withdrawn",
            map[string]any{"error": deleteErr.Error()},
        )
    }
}

func newOpaqueToken() (string, error) {
    material := make([]byte, 32)
    if _, readErr := rand.Read(material); nil != readErr {
        return "", readErr
    }

    return base64.RawURLEncoding.EncodeToString(material), nil
}
