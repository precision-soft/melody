package config

import (
    "path/filepath"

    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func (instance *Configuration) registerDefaultParameters(
    projectDirectory string,
) {
    instance.registerKeylessParameter(KernelProjectDirectory, projectDirectory)
    instance.registerKeylessParameter(KernelLogsDirectory, filepath.Join("%"+KernelProjectDirectory+"%", "var", "log"))
    instance.registerKeylessParameter(KernelCacheDirectory, filepath.Join("%"+KernelProjectDirectory+"%", "var", "cache"))

    for _, key := range frameworkEnvironmentKeys() {
        instance.registerFrameworkEnvironmentKey(key)
    }
}

func (instance *Configuration) registerKeylessParameter(name string, template string) {
    instance.refuseDuplicateDefault(name, name)

    /* no key feeds it, so the name identifies it as it does a runtime parameter */
    parameter := newParameter("", template, template, true)
    parameter.name = name

    instance.parameters[name] = parameter
}

func (instance *Configuration) registerFrameworkEnvironmentKey(key configcontract.EnvironmentKey) {
    instance.refuseDuplicateDefault(key.Parameter, key.Key)

    _, isSet := instance.environment.Get(key.Key)

    parameter := newParameter(key.Key, environmentPlaceholder(key.Key), nil, false == isSet)
    instance.parameters[key.Parameter] = parameter

    instance.recordEnvironmentKeyDeclarationLocked(frameworkEnvironmentKeyOwner, key)

    /* the table's flag marks the key whatever the name patterns, which an application may replace or empty */
    if true == key.Secret {
        instance.recordExplicitSecretEnvironmentKeyLocked(key.Key)
        instance.recordExplicitSecretParameterLocked(key.Parameter)
        parameter.isSecret.Store(true)
        /* the live set too, which a parameter reading %env(KEY)% asks at its resolution, as DeclareEnvironmentKey writes it */
        instance.propagateEnvironmentKeySecretMarkLocked(key.Key)
    }
}

func (instance *Configuration) refuseDuplicateDefault(name string, environmentKey string) {
    if nil == instance.getInternalParameter(name) {
        return
    }

    exception.Panic(
        exception.NewError(
            "duplicate parameter name when setting defaults",
            map[string]any{
                "parameterName":  name,
                "environmentKey": environmentKey,
            },
            nil,
        ),
    )
}
