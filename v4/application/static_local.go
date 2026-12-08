//go:build !melody_static_embedded

package application

import (
    "errors"
    "io/fs"
    "os"
    "strings"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http/static"
)

func newStaticFileServerConfig(
    embeddedPublicFiles fs.FS,
    configuration configcontract.Configuration,
) static.Config {
    _ = embeddedPublicFiles

    staticConfig := static.Config{
        Mode:             static.ModeFilesystem,
        PublicDirectory:  configuration.Http().PublicDirectory(),
        IndexFile:        configuration.Http().StaticIndexFile(),
        CacheDisabled:    configuration.Http().StaticCacheDisabled(),
        ExcludedPathList: configuration.Http().StaticExcludedPaths(),
        Root:             configuration.Kernel().ProjectDirectory(),
    }

    /* the file server refuses a max age beside CacheDisabled */
    if false == staticConfig.CacheDisabled {
        staticConfig.CacheMaxAge = bound.Of(configuration.Http().StaticCacheMaxAge().Value)
    }

    return staticConfig
}

/* refuseAnUnservablePublicDirectory refuses, in http mode only, a public directory the environment names that the file server cannot serve; a cli process serves no file */
func refuseAnUnservablePublicDirectory(configuration configcontract.Configuration, mode string) {
    if config.ModeHttp != mode {
        return
    }

    refuseAnExplicitPublicDirectoryThatIsNotADirectory(configuration)
}

/* the default may be absent, an application with no assets; one the environment names is meant to be served */
func refuseAnExplicitPublicDirectoryThatIsNotADirectory(configuration configcontract.Configuration) {
    /* a configuration that does not carry the key has no explicit value to refuse */
    parameter := configuration.Get(config.KernelPublicDirectory)
    if true == exception.IsNil(parameter) || true == parameter.IsDefault() {
        return
    }

    /* resolved as the file server resolves it */
    publicDirectory := strings.TrimSpace(configuration.Http().PublicDirectory())
    if "" == publicDirectory {
        publicDirectory = "public"
    }

    publicDirectory = config.AnchorPath(publicDirectory, configuration.Kernel().ProjectDirectory())

    publicDirectoryInfo, publicDirectoryErr := os.Stat(publicDirectory)
    if nil != publicDirectoryErr {
        message := "the public directory cannot be read"
        if true == errors.Is(publicDirectoryErr, fs.ErrNotExist) {
            message = "the public directory does not exist"
        }

        exception.Panic(
            exception.NewError(
                message,
                publicDirectoryRefusalContext(parameter, publicDirectory),
                publicDirectoryErr,
            ),
        )
    }

    if false == publicDirectoryInfo.IsDir() {
        exception.Panic(
            exception.NewError(
                "the public directory is a file",
                publicDirectoryRefusalContext(parameter, publicDirectory),
                nil,
            ),
        )
    }
}

func publicDirectoryRefusalContext(parameter configcontract.Parameter, publicDirectory string) exceptioncontract.Context {
    /* an overridden parameter reads no key, so the refusal names the override, not the key it made unread */
    if true == parameter.IsOverridden() {
        return exceptioncontract.Context{
            "parameterName":   config.KernelPublicDirectory,
            "overridden":      true,
            "publicDirectory": publicDirectory,
        }
    }

    return exceptioncontract.Context{
        "environmentKey":  config.PublicDirectoryKey,
        "publicDirectory": publicDirectory,
    }
}
