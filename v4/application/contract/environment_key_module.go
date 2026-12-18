package contract

import (
    configcontract "github.com/precision-soft/melody/v4/config/contract"
)

/* EnvironmentKeyRegistrar is handed to a module first in Boot, before any parameter hook and before the configuration resolves. */
type EnvironmentKeyRegistrar interface {
    DeclareEnvironmentKey(key configcontract.EnvironmentKey)
}

/* EnvironmentKeyModule declares the .env keys a module owns; see .documentation/package/CONFIG.md. */
type EnvironmentKeyModule interface {
    Module
    RegisterEnvironmentKeys(registrar EnvironmentKeyRegistrar)
}
