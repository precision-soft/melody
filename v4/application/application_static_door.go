package application

import (
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/http/static"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/bootseam"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* withStaticServingDoors hands the built-in file server the application's range, precompressed and compressed cache doors, under either static build; a relative cache directory is anchored at the project directory, as the public directory is */
func withStaticServingDoors(staticConfig static.Config, applicationConfig ApplicationConfig, projectDirectory string) static.Config {
    staticConfig.Range = applicationConfig.StaticRange
    staticConfig.Precompressed = applicationConfig.StaticPrecompressed
    staticConfig.Precompressed.Encodings = copyEncodingList(applicationConfig.StaticPrecompressed.Encodings)
    staticConfig.CompressedCache = applicationConfig.StaticCompressedCache
    staticConfig.CompressedCache.ExcludedContentTypes = copyStringList(applicationConfig.StaticCompressedCache.ExcludedContentTypes)

    if true == staticConfig.CompressedCache.Enabled {
        staticConfig.CompressedCache.Directory = config.AnchorPath(staticConfig.CompressedCache.Directory, projectDirectory)
    }

    return staticConfig
}

func copyEncodingList(encodingList []static.Encoding) []static.Encoding {
    if nil == encodingList {
        return nil
    }

    return append([]static.Encoding{}, encodingList...)
}

func copyStringList(list []string) []string {
    if nil == list {
        return nil
    }

    return append([]string{}, list...)
}

/* collectUnavailableStaticCompressedCache warns, in http mode, of an enabled compressed cache whose directory is missing or unwritable: the file server then serves identity */
func (instance *Application) collectUnavailableStaticCompressedCache() {
    if config.ModeHttp != instance.runtimeFlags.Mode() || nil == instance.httpMiddlewares {
        return
    }

    unavailableErr := static.CompressedCacheUnavailable(bootseam.NewToken(), instance.httpMiddlewares.staticConfig)
    if nil == unavailableErr {
        return
    }

    instance.bootWarnings = append(instance.bootWarnings, internal.BootWarning{
        Name:    internal.BootWarningNameStaticCompressedCacheUnavailable,
        Message: "the static compressed cache directory is missing or unwritable: the file server serves identity where it would serve a cached gzip",
        Context: loggingcontract.Context{
            "field":     "ApplicationConfig.StaticCompressedCache.Directory",
            "directory": instance.httpMiddlewares.staticConfig.CompressedCache.Directory,
            "cause":     unavailableErr.Error(),
        },
    })
}
