package http

import (
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

/* RegenerateRequestSession rotates the id of the request's session, drops its csrf secret and publishes the rotated session on the request; write the authenticated identity to the session it returns. */
func RegenerateRequestSession(request httpcontract.Request) (sessioncontract.Session, error) {
    if true == exception.IsNil(request) {
        return nil, exception.NewError("request is nil in regenerate request session", nil, nil)
    }

    currentSession, currentSessionErr := RequestSession(request)
    if nil != currentSessionErr {
        return nil, currentSessionErr
    }

    /* refused here, since a replacement manager may not refuse it */
    if cause, isUnavailable := session.SessionUnavailableCause(currentSession); true == isUnavailable {
        return nil, unavailableRequestSessionRefusal(cause)
    }

    runtimeInstance := request.RuntimeInstance()
    if nil == runtimeInstance {
        return nil, exception.NewError("request has no runtime in regenerate request session", nil, nil)
    }

    sessionManager, sessionManagerErr := runtime.FromRuntime[sessioncontract.Manager](runtimeInstance, session.ServiceSessionManager,
    )
    if nil != sessionManagerErr {
        return nil, sessionManagerErr
    }

    rotationRuntime, releaseRotationRuntime, regenerateErr := storageCallRuntime(runtimeInstance, sessionManager, "http.RegenerateRequestSession")
    defer releaseRotationRuntime()

    if nil != regenerateErr {
        return nil, regenerateErr
    }

    rotatedSession, regenerateErr := sessionManager.RegenerateSession(rotationRuntime, currentSession)
    if nil != regenerateErr {
        return nil, markSessionUnavailable(namedStorageBound(runtimeInstance.Context(), rotationRuntime.Context(), regenerateErr))
    }

    /* a token rendered before the sign-in must not verify after it */
    rotatedSession.Delete(SessionKeyCsrf)

    if publishErr := SetRequestSession(request, rotatedSession); nil != publishErr {
        return nil, publishErr
    }

    return rotatedSession, nil
}

/* AdmitRequestSession records the request's session under the account and ends the account's oldest sessions past the manager's cap; an application that signs in by hand passes security.SessionAccount of the firewall and the identifier, the account the login door uses. */
func AdmitRequestSession(request httpcontract.Request, account string) error {
    if true == exception.IsNil(request) {
        return exception.NewError("request is nil in admit request session", nil, nil)
    }

    currentSession, currentSessionErr := RequestSession(request)
    if nil != currentSessionErr {
        return currentSessionErr
    }

    if cause, isUnavailable := session.SessionUnavailableCause(currentSession); true == isUnavailable {
        return unavailableRequestSessionRefusal(cause)
    }

    runtimeInstance := request.RuntimeInstance()
    if nil == runtimeInstance {
        return exception.NewError("request has no runtime in admit request session", nil, nil)
    }

    sessionManager, sessionManagerErr := runtime.FromRuntime[sessioncontract.Manager](runtimeInstance, session.ServiceSessionManager)
    if nil != sessionManagerErr {
        return sessionManagerErr
    }

    admissionRuntime, releaseAdmissionRuntime, admissionErr := storageCallRuntime(runtimeInstance, sessionManager, "http.AdmitRequestSession")
    defer releaseAdmissionRuntime()

    if nil != admissionErr {
        return admissionErr
    }

    if admitErr := sessionManager.AdmitSession(admissionRuntime, currentSession, account); nil != admitErr {
        return markSessionUnavailable(namedStorageBound(runtimeInstance.Context(), admissionRuntime.Context(), admitErr))
    }

    return nil
}

/* unavailableRequestSessionRefusal is the 503 of a door handed the unavailable session an outage left on the request */
func unavailableRequestSessionRefusal(cause error) error {
    if false == exception.AnswersUnavailable(cause) {
        cause = exception.MarkInfrastructureFailure(cause)
    }

    if false == exception.ChainIs(cause, session.ErrSessionUnavailable) {
        cause = markSessionUnavailable(cause)
    }

    return cause
}

/* SetRequestSessionTtl gives the request's session a lifetime of its own, a "remember me" sign-in, through the session manager's SetSessionTtl: persisted with it, carried across a rotation and written as the cookie's Max-Age; absent goes back to the manager's ttl, and a ttl past ManagerConfig.MaxSessionTtl is refused. It touches no storage: the response's save stores it. */
func SetRequestSessionTtl(request httpcontract.Request, ttl bound.Duration) error {
    if true == exception.IsNil(request) {
        return exception.NewError("request is nil in set request session ttl", nil, nil)
    }

    currentSession, currentSessionErr := RequestSession(request)
    if nil != currentSessionErr {
        return currentSessionErr
    }

    /* an unavailable session is refused here as at the other doors, whatever the manager a decorator put in place reads it as */
    if cause, isUnavailable := session.SessionUnavailableCause(currentSession); true == isUnavailable {
        return unavailableRequestSessionRefusal(cause)
    }

    runtimeInstance := request.RuntimeInstance()
    if nil == runtimeInstance {
        return exception.NewError("request has no runtime in set request session ttl", nil, nil)
    }

    sessionManager, sessionManagerErr := runtime.FromRuntime[sessioncontract.Manager](runtimeInstance, session.ServiceSessionManager)
    if nil != sessionManagerErr {
        return sessionManagerErr
    }

    return sessionManager.SetSessionTtl(currentSession, ttl)
}
