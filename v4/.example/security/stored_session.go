package security

import (
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodysession "github.com/precision-soft/melody/v4/session"
    melodysessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

/* StoredSessionIsLive answers whether the session storage still holds the session named. */
func StoredSessionIsLive(runtimeInstance melodycontainercontract.Runtime, sessionId string) (bool, error) {
    sessionStorage, sessionStorageErr := melodyruntime.FromRuntime[melodysessioncontract.Storage](
        runtimeInstance,
        melodysession.ServiceSessionStorage,
    )
    if nil != sessionStorageErr {
        return false, sessionStorageErr
    }

    loadResult, loadErr := sessionStorage.Load(runtimeInstance, sessionId, melodysessioncontract.LoadOptions{})

    return loadResult.Found, loadErr
}
