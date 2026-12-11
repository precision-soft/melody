package internal

import (
    stdpath "path"
    "strings"
    "unicode"
)

/* DoorPathIsLiteral answers whether a firewall door path is one the router serves as written: absolute, canonical, with no escape, query, fragment or parameter segment */
func DoorPathIsLiteral(path string) bool {
    if false == strings.HasPrefix(path, "/") || true == strings.ContainsAny(path, "%?#\\") || true == strings.ContainsFunc(path, unicode.IsSpace) {
        return false
    }

    if "/" == path {
        return true
    }

    declaredPath := strings.TrimSuffix(path, "/")
    if stdpath.Clean(declaredPath) != declaredPath {
        return false
    }

    for _, segment := range strings.Split(declaredPath, "/") {
        /* {name} too: the router refuses that foreign parameter syntax, so the door would never be served */
        if true == strings.HasPrefix(segment, ":") || true == strings.HasPrefix(segment, "*") || (true == strings.HasPrefix(segment, "{") && true == strings.HasSuffix(segment, "}")) {
            return false
        }
    }

    return true
}
