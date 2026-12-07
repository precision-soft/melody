package static

import (
    "crypto/sha256"
    "encoding/hex"
    "fmt"
    "io/fs"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/internal/entitytag"
    "github.com/precision-soft/melody/v4/version"
)

/* GenerateEtag derives the entity tag from the size and the modification time at nanosecond resolution, or from the size and the build version for a filesystem with no modification time, as an embedded one is. The published tag is a truncated sha256 of that derivation, so it discloses neither. */
func GenerateEtag(info fs.FileInfo, weak bool) string {
    if nil == info {
        return ""
    }

    if true == info.ModTime().IsZero() {
        return formatEtag(digestEtagInput(fmt.Sprintf("%d-%s", info.Size(), version.BuildVersion())), weak)
    }

    return formatEtag(entitytag.OfSizeAndModificationTime(info.Size(), info.ModTime().UnixNano()), weak)
}

func digestEtagInput(input string) string {
    return entitytag.Digest(input)
}

func formatEtag(etag string, weak bool) string {
    if true == weak {
        return fmt.Sprintf("W/%q", etag)
    }

    return fmt.Sprintf("%q", etag)
}

/* EtagMatchesIfNoneMatch applies the RFC weak comparison over the comma-separated list, ignoring W/ on either side. The wildcard form is deliberately not honoured, since it would make a client header an unconditional 304. */
func EtagMatchesIfNoneMatch(ifNoneMatch string, etag string) bool {
    if "" == strings.TrimSpace(ifNoneMatch) || "" == etag {
        return false
    }

    normalizedEtag := strings.TrimPrefix(etag, "W/")

    for _, candidate := range strings.Split(ifNoneMatch, ",") {
        candidate = strings.TrimSpace(candidate)
        if "" == candidate {
            continue
        }

        if normalizedEtag == strings.TrimPrefix(candidate, "W/") {
            return true
        }
    }

    return false
}

/* entityTag is the tag the server sends for a representation, a coded one carrying its coding inside the quotes, "<tag>-gzip", so no tag of one representation validates another. A file that carries a modification time is tagged as GenerateEtag tags it. One that carries none, every file of an embedded filesystem, is tagged by its size and a digest of its bytes: the build version GenerateEtag falls back to is melody's own, and it does not move when an application ships a changed asset of the same size, so a revalidating client would be answered 304 over stale bytes. A file that cannot be read keeps GenerateEtag's tag. */
func (instance *FileServer) entityTag(relativePath string, fileInfo fs.FileInfo, coding string) string {
    if nil == fileInfo {
        return ""
    }

    value := ""
    if false == fileInfo.ModTime().IsZero() {
        value = entitytag.OfSizeAndModificationTime(fileInfo.Size(), fileInfo.ModTime().UnixNano())
    } else if digest, found := instance.contentDigest(relativePath, fileInfo); true == found {
        value = strconv.FormatInt(fileInfo.Size(), 10) + "-" + digest
    } else {
        value = digestEtagInput(fmt.Sprintf("%d-%s", fileInfo.Size(), version.BuildVersion()))
    }

    if "" != coding {
        value = value + "-" + coding
    }

    return formatEtag(value, instance.config.weakEtag)
}

/* contentDigest is a truncated sha256 of a file's bytes, kept per path and size for the life of the server, since the bytes of a filesystem without modification times are fixed while it serves; one whose bytes change keeps the first digest, so such a filesystem must report modification times. */
func (instance *FileServer) contentDigest(relativePath string, fileInfo fs.FileInfo) (string, bool) {
    cacheKey := relativePath + "\x00" + strconv.FormatInt(fileInfo.Size(), 10)
    if nil != instance.contentTags {
        if cached, found := instance.contentTags.Load(cacheKey); true == found {
            return cached.(string), true
        }
    }

    content, readErr := fs.ReadFile(instance.fileSystem, relativePath)
    if nil != readErr {
        return "", false
    }

    digest := sha256.Sum256(content)
    encoded := hex.EncodeToString(digest[:8])

    if nil != instance.contentTags {
        instance.contentTags.Store(cacheKey, encoded)
    }

    return encoded, true
}
