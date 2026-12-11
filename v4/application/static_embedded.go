//go:build melody_static_embedded

package application

import (
    "io/fs"

    "github.com/precision-soft/melody/v4/bound"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http/static"
)

func newStaticFileServerConfig(
    embeddedPublicFiles fs.FS,
    configuration configcontract.Configuration,
) static.Config {
    /* read through the interface: a typed-nil fs.FS passes the plain comparison and would die later inside fs.Stat instead of in this refusal that names the argument */
    if true == exception.IsNil(embeddedPublicFiles) {
        exception.Panic(
            exception.NewError(
                "embedded public files are not provided",
                exceptioncontract.Context{
                    "buildTag":        "melody_static_embedded",
                    "publicDirectory": configuration.Http().PublicDirectory(),
                },
                nil,
            ),
        )
    }

    staticConfig := static.Config{
        Mode:             static.ModeEmbedded,
        PublicDirectory:  configuration.Http().PublicDirectory(),
        IndexFile:        configuration.Http().StaticIndexFile(),
        CacheDisabled:    configuration.Http().StaticCacheDisabled(),
        ExcludedPathList: configuration.Http().StaticExcludedPaths(),
        Root:             "",
        FileSystem:       embeddedPublicFiles,
    }

    /* the file server refuses a max age beside CacheDisabled */
    if false == staticConfig.CacheDisabled {
        staticConfig.CacheMaxAge = bound.Of(configuration.Http().StaticCacheMaxAge().Value)
    }

    return staticConfig
}

/* the embedded build serves its embedded filesystem, so no public directory is read */
func refuseAnUnservablePublicDirectory(configuration configcontract.Configuration, mode string) {
    _ = configuration
    _ = mode
}
