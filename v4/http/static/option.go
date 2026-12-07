package static

import (
    "io/fs"
    "slices"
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

    /* Range is how a GET's Range header is answered: 206 for one range or a multipart/byteranges set, 416 for a set no range of which reaches the file, If-Range compared strongly; the zero value honours it. */
    Range RangeConfig

    /* Precompressed serves <file>.br and <file>.gz beside a file as its coded form to a client that accepts the coding, each with its own entity tag; the zero value serves them. */
    Precompressed PrecompressedConfig

    /* CompressedCache gzips a file that has no precompressed sibling into a directory on disk, once, and serves the entry as a sibling; the zero value keeps no cache. */
    CompressedCache CompressedCacheConfig

    /* FileSystem is the filesystem served in the embedded mode; nil is refused there and it is ignored in the filesystem mode. The content tag of a file with no modification time, every file of an embedded filesystem, is kept per path and size for the life of the server: the bytes of a filesystem without modification times must not change while it serves, or a same-length change is answered 304 over stale bytes; a mutable filesystem must report modification times. */
    FileSystem fs.FS
}

/* RangeConfig is how the file server answers a Range header. Overlapping and adjacent ranges are always merged, so one answer carries at most the file's bytes. */
type RangeConfig struct {
    /* Disabled ignores Range and sends no Accept-Ranges, every GET answered whole. */
    Disabled bool

    /* MaxRanges is the range count, before merging, past which a Range header is ignored and the file answered whole: 64 by default, at least 1, where a multi-range request is answered whole, unlimited refused. */
    MaxRanges bound.Count

    /* CoalesceGap is the gap in bytes at most which two ranges are merged into one part, since a part header costs more than the bytes it skips: 128 by default, at least 0, which merges overlapping and adjacent ranges only, unlimited refused. */
    CoalesceGap bound.Count
}

/* Encoding is a content coding the file server reads from a precompressed sibling file. */
type Encoding string

const (
    /* EncodingBrotli is read from the ".br" sibling */
    EncodingBrotli Encoding = "br"
    /* EncodingGzip is read from the ".gz" sibling */
    EncodingGzip Encoding = "gzip"
    /* EncodingZstandard is read from the ".zst" sibling; it is not in the default list */
    EncodingZstandard Encoding = "zstd"
)

/* PrecompressedConfig is which sibling files the file server serves as a file's coded form. A sibling is not checked against its file's age: it is the deployment's statement. */
type PrecompressedConfig struct {
    /* Disabled serves the file alone and sends no Vary: Accept-Encoding for siblings. */
    Disabled bool

    /* EncodingList is the codings looked for, in the server's order of preference, a client's quality weighing first: nil reads as [EncodingBrotli, EncodingGzip]; an empty list, an unknown coding and one listed twice are refused naming the field. */
    EncodingList []Encoding
}

var cacheMaxAgeRule = bound.Rule[int]{
    Name:    "Config.CacheMaxAge",
    Default: 3600,
    Minimum: 0,
}

var rangeMaxRangesRule = bound.Rule[int]{
    Name:    "RangeConfig.MaxRanges",
    Default: 64,
    Minimum: 1,
}

var rangeCoalesceGapRule = bound.Rule[int]{
    Name:    "RangeConfig.CoalesceGap",
    Default: 128,
    Minimum: 0,
}

const precompressedEncodingListField = "Config.Precompressed.EncodingList"

/* siblingExtensionByEncoding is the file name extension of each coding's sibling */
var siblingExtensionByEncoding = map[Encoding]string{
    EncodingBrotli:    ".br",
    EncodingGzip:      ".gz",
    EncodingZstandard: ".zst",
}

func defaultEncodingList() []Encoding {
    return []Encoding{EncodingBrotli, EncodingGzip}
}

func resolveEncodingList(config PrecompressedConfig) []Encoding {
    if true == config.Disabled {
        return nil
    }

    if nil == config.EncodingList {
        return defaultEncodingList()
    }

    if 0 == len(config.EncodingList) {
        exception.Panic(
            exception.NewError(
                "the precompressed encoding list is empty",
                exceptioncontract.Context{
                    "field": precompressedEncodingListField,
                    "door":  "Config.Precompressed.Disabled",
                },
                nil,
            ),
        )
    }

    resolved := make([]Encoding, 0, len(config.EncodingList))
    for _, encoding := range config.EncodingList {
        if _, known := siblingExtensionByEncoding[encoding]; false == known {
            exception.Panic(
                exception.NewError(
                    "the precompressed encoding is unknown",
                    exceptioncontract.Context{
                        "field":    precompressedEncodingListField,
                        "encoding": string(encoding),
                    },
                    nil,
                ),
            )
        }

        if true == slices.Contains(resolved, encoding) {
            exception.Panic(
                exception.NewError(
                    "the precompressed encoding is listed twice",
                    exceptioncontract.Context{
                        "field":    precompressedEncodingListField,
                        "encoding": string(encoding),
                    },
                    nil,
                ),
            )
        }

        resolved = append(resolved, encoding)
    }

    return resolved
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

    rangeEnabled bool
    maxRanges    int
    coalesceGap  int64
    encodingList []Encoding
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

    maxRanges, maxRangesErr := bound.Resolve(config.Range.MaxRanges, rangeMaxRangesRule)
    if nil != maxRangesErr {
        exception.Panic(exception.FromError(maxRangesErr))
    }

    coalesceGap, coalesceGapErr := bound.Resolve(config.Range.CoalesceGap, rangeCoalesceGapRule)
    if nil != coalesceGapErr {
        exception.Panic(exception.FromError(coalesceGapErr))
    }

    return &fileServerConfig{
        rangeEnabled:         false == config.Range.Disabled,
        maxRanges:            maxRanges.Value,
        coalesceGap:          int64(coalesceGap.Value),
        encodingList:         resolveEncodingList(config.Precompressed),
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
