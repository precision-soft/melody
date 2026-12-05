package static

import (
    "io/fs"
    "strings"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

type Mode string

const (
    ModeFilesystem Mode = "filesystem"
    ModeEmbedded   Mode = "embedded"
)

/* DefaultAllowedDotPrefix is the one dot-prefixed element a file server retrieves by default: RFC 8615 publishes an ACME http-01 challenge, security.txt and assetlinks.json under it. */
const DefaultAllowedDotPrefix = ".well-known"

/* AllowedDotPrefixAll is the AllowedDotPrefixList entry that admits every dot-prefixed element at any depth, for a deployment serving a tree whose dot directories it means to publish. */
const AllowedDotPrefixAll = "*"

/* Config is what a file server serves and how. A field left out takes its default: the filesystem mode, the "public" directory under the root ".", "index.html", no strip prefix, Cache-Control public with a 3600s max-age, private on a request http.MarkResponsePrivate marked, and strong entity tags, ".well-known" the one dot-prefixed element retrieved, no path excluded. NewFileServer copies it, lists included, so the server is immutable once built. */
type Config struct {
    /* Mode is filesystem or embedded; "" reads as filesystem. */
    Mode Mode

    /* PublicDirectory is the directory served, relative to Root in the filesystem mode and inside FileSystem in the embedded mode; "" reads as "public" in the filesystem mode and as the filesystem's root in the embedded mode. */
    PublicDirectory string

    /* IndexFile answers a request for the mount root alone, a request naming any other directory being declined; "" reads as "index.html". */
    IndexFile string

    /* StripPrefix is the leading path cut from a request before the file is looked up; it must start with a slash, refused otherwise naming the field, and "" strips nothing. */
    StripPrefix string

    /* CacheDisabled sends no ETag or Last-Modified, so no conditional request can be answered 304, and no Cache-Control but a bare private on a request http.MarkResponsePrivate marked. */
    CacheDisabled bool

    /* CacheMaxAge is the max-age in seconds written while the cache is on: 3600 by default, at least 0, which is "always revalidate", unlimited refused. It is refused beside CacheDisabled. */
    CacheMaxAge bound.Count

    /* PrivateMarkIgnored answers a request http.MarkResponsePrivate marked as an unmarked one, public while the cache is on, for a server whose files are the same for every client and meant for a shared cache. The security listeners mark a request a firewall rule admitted, an access rule other than PUBLIC_ACCESS claims, or a firewall covers with no access rule claiming it. */
    PrivateMarkIgnored bool

    WeakEtag bool

    /* AllowedDotPrefixList names the dot-prefixed first path elements the file server may retrieve; every other dot-prefixed element is refused, and the allowance never reaches past the first element. An AllowedDotPrefixAll entry admits every dot-prefixed element at any depth. nil reads as [DefaultAllowedDotPrefix]; an empty list refuses every dot-prefixed path. */
    AllowedDotPrefixList []string

    /* ExcludedPathList names the path prefixes the file server declines without looking at the disk, handing them down the chain to the application. An entry is a prefix of the request path as security.NewPathPrefixMatcher reads it, before the strip prefix and any fold, so a firewall rule and this list select the same requests; a request for the mount root is compared a second time with the index file the root resolves to, so an entry naming the index file declines "/" too; an empty entry switches the server off; an entry without its leading slash gets one. The default excludes nothing. An entry is written decoded, as the router reads the path, with %2F for a separator inside a segment: a percent escape other than %2F excludes only a path whose name holds the percent sign literally. */
    ExcludedPathList []string

    /* Root is the directory PublicDirectory is joined to in the filesystem mode; "" reads as ".". */
    Root string

    /* FileSystem is the filesystem served in the embedded mode; nil is refused there and it is ignored in the filesystem mode. The content tag of a file with no modification time, every file of an embedded filesystem, is kept per path and size for the life of the server: the bytes of a filesystem without modification times must not change while it serves, or a same-length change is answered 304 over stale bytes; a mutable filesystem must report modification times. */
    FileSystem fs.FS
}

var cacheMaxAgeRule = bound.Rule[int]{
    Name:    "Config.CacheMaxAge",
    Default: 3600,
    Minimum: 0,
}

type fileServerConfig struct {
    mode            Mode
    publicDirectory string
    indexFile       string
    stripPrefix     string
    enableCache     bool
    cacheMaxAge     int
    weakEtag        bool

    privateMarkIgnored bool

    allowedDotPrefixList []string
    excludedPathList     []string
}

func copyExcludedPathList(excludedPathList []string) []string {
    copied := []string{}
    for _, excludedPath := range excludedPathList {
        /* an entry without a leading slash could never match, so it is normalized; the configuration door refuses one */
        if 0 < len(excludedPath) && '/' != excludedPath[0] {
            excludedPath = "/" + excludedPath
        }

        copied = append(copied, excludedPath)
    }

    return copied
}

func copyAllowedDotPrefixList(allowedDotPrefixList []string) []string {
    if nil == allowedDotPrefixList {
        return []string{DefaultAllowedDotPrefix}
    }

    return append([]string{}, allowedDotPrefixList...)
}

/* resolveFileServerConfig decides every default of the configuration and copies both lists, so the server is immutable once built: requests read these fields with no lock. A max age the rule refuses, or one set beside CacheDisabled, panics naming the field. */
func resolveFileServerConfig(config Config) *fileServerConfig {
    if true == config.CacheDisabled && false == config.CacheMaxAge.IsAbsent() {
        exception.Panic(
            exception.NewError(
                "the cache max age is refused while the cache is disabled",
                exceptioncontract.Context{
                    "field": cacheMaxAgeRule.Name,
                },
                nil,
            ),
        )
    }

    cacheMaxAge, cacheMaxAgeErr := bound.Resolve(config.CacheMaxAge, cacheMaxAgeRule)
    if nil != cacheMaxAgeErr {
        exception.Panic(exception.FromError(cacheMaxAgeErr))
    }

    mode := config.Mode
    if "" == mode {
        mode = ModeFilesystem
    }

    if ModeFilesystem != mode && ModeEmbedded != mode {
        exception.Panic(
            exception.NewError(
                "the static mode is unknown",
                exceptioncontract.Context{
                    "field": "Config.Mode",
                    "mode":  string(mode),
                },
                nil,
            ),
        )
    }

    indexFile := config.IndexFile
    if "" == indexFile {
        indexFile = "index.html"
    }

    /* a prefix without its leading slash never prefixes a request path, so the server would serve nothing */
    if "" != config.StripPrefix && false == strings.HasPrefix(config.StripPrefix, "/") {
        exception.Panic(
            exception.NewError(
                "the static strip prefix must start with a slash",
                exceptioncontract.Context{
                    "field":       "Config.StripPrefix",
                    "stripPrefix": config.StripPrefix,
                },
                nil,
            ),
        )
    }

    return &fileServerConfig{
        mode:                 mode,
        publicDirectory:      strings.TrimSpace(config.PublicDirectory),
        indexFile:            indexFile,
        stripPrefix:          config.StripPrefix,
        enableCache:          false == config.CacheDisabled,
        cacheMaxAge:          cacheMaxAge.Value,
        weakEtag:             config.WeakEtag,
        privateMarkIgnored:   config.PrivateMarkIgnored,
        allowedDotPrefixList: copyAllowedDotPrefixList(config.AllowedDotPrefixList),
        excludedPathList:     copyExcludedPathList(config.ExcludedPathList),
    }
}
