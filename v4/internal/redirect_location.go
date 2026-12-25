package internal

import (
    "net/textproto"
    neturl "net/url"
    "strings"
)

/* IsExternalRedirectLocation reads the location as a browser will, trimmed as net/textproto writes it: a backslash leaves the origin, since several browsers fold it to "/" */
func IsExternalRedirectLocation(location string) bool {
    emittedLocation := textproto.TrimString(location)

    if true == strings.Contains(emittedLocation, "\\") {
        return true
    }

    if true == strings.HasPrefix(emittedLocation, "//") {
        return true
    }

    parsedLocation, parseErr := neturl.Parse(emittedLocation)
    if nil != parseErr {
        return true
    }

    return "" != parsedLocation.Scheme
}
