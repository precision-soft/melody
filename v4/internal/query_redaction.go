package internal

import (
    "net/url"
    "regexp"
    "strings"
)

/* RedactQueryValuesForDiagnostics keeps the parameter names of a raw query string and redacts every value, pair by pair and in place: names keep their order and repetitions, and only the text after the first "=" becomes the marker. A name that does not decode redacts the whole query, a pair with no "=" becomes the marker whole, and an empty query or segment stays empty. */
func RedactQueryValuesForDiagnostics(rawQuery string) string {
    if "" == rawQuery {
        return ""
    }

    pairs := strings.Split(rawQuery, "&")
    redacted := make([]string, 0, len(pairs))

    for _, pair := range pairs {
        name, _, hasValue := strings.Cut(pair, "=")

        if _, unescapeErr := url.QueryUnescape(name); nil != unescapeErr {
            return RedactedQueryValue
        }

        if "" == pair {
            redacted = append(redacted, "")

            continue
        }

        if false == hasValue {
            redacted = append(redacted, RedactedQueryValue)

            continue
        }

        redacted = append(redacted, name+"="+RedactedQueryValue)
    }

    return strings.Join(redacted, "&")
}

/* RedactRefererForDiagnostics redacts a Referer the way RedactQueryValuesForDiagnostics redacts the request's own query: the url keeps its scheme, host and path, its query keeps the parameter names with every value redacted, and its fragment and any user information are dropped, since a page that carries a credential in its address hands it on in the Referer of every same-origin request that follows. A Referer that does not parse loses its user information and is then cut at its first "?" or "#". */
func RedactRefererForDiagnostics(referer string) string {
    if "" == referer {
        return ""
    }

    parsedReferer, parseErr := url.Parse(referer)
    if nil != parseErr {
        /* the user information goes before the cut, since a raw "?" or "#" may sit inside a password */
        withoutUserInfo := RedactUrlUserInfoForDiagnostics(referer)
        if cutIndex := strings.IndexAny(withoutUserInfo, "?#"); 0 <= cutIndex {
            return withoutUserInfo[:cutIndex]
        }

        return withoutUserInfo
    }

    parsedReferer.User = nil
    parsedReferer.Fragment = ""
    parsedReferer.RawFragment = ""
    parsedReferer.RawQuery = RedactQueryValuesForDiagnostics(parsedReferer.RawQuery)

    return parsedReferer.String()
}

/* RedactUrlUserInfoForDiagnostics drops the user information of an url-shaped text whether it parses or not: what lies between the authority's start and its last "@" is removed, so a value refused because it does not parse never quotes a password either. A value that does not parse loses everything up to its last "@", since a raw "/", "?" or "#" in its password would otherwise end the authority early. */
func RedactUrlUserInfoForDiagnostics(value string) string {
    authorityStart, userInfoEnd := urlUserInfoBounds(value)
    if 0 > userInfoEnd {
        return value
    }

    return value[:authorityStart] + value[userInfoEnd+1:]
}

func urlUserInfoBounds(value string) (int, int) {
    authorityStart := 0
    if schemeIndex := strings.Index(value, "://"); 0 <= schemeIndex {
        authorityStart = schemeIndex + len("://")
    } else if true == strings.HasPrefix(value, "//") {
        authorityStart = len("//")
    }

    /* a parsed url's authority ends at its first "/", "?" or "#"; an unparsable one may hold them in a raw password, so its user information runs to its last "@" */
    authorityEnd := len(value)
    if _, parseErr := url.Parse(value); nil == parseErr {
        if endIndex := strings.IndexAny(value[authorityStart:], "/?#"); 0 <= endIndex {
            authorityEnd = authorityStart + endIndex
        }
    }

    atIndex := strings.LastIndex(value[authorityStart:authorityEnd], "@")
    if 0 > atIndex {
        return authorityStart, -1
    }

    return authorityStart, authorityStart + atIndex
}

const RedactedQueryValue = "xxxxx"

var urlInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^\s"'<>]+`)

/* sqlDriverDsnUserInfoInText matches the user:password of a go sql driver dsn ahead of its "@/", "@(" or "@protocol(", a password starting with "//" left to urlInText */
var sqlDriverDsnUserInfoInText = regexp.MustCompile(`(^|[\s"'=(\[,])[^\s"'=(\[,:/@]+:(?:(?:[^\s/]|/[^\s/])[^\s]*?)?@((?:[A-Za-z0-9]*\(|/))`)

var passwordKeyValueInText = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])(password\s*=\s*)('[^']*'|"[^"]*"|[^\s;&'"]+)`)

/* RedactUrlUserInfoInText replaces with RedactedQueryValue the user information of every url, of every go sql driver dsn and the value of every password= pair an error message or another free text carries, so a password a provider's error quotes is not shown; a url's user information is read as RedactUrlUserInfoForDiagnostics reads it */
func RedactUrlUserInfoInText(text string) string {
    redacted := urlInText.ReplaceAllStringFunc(
        text,
        func(urlText string) string {
            authorityStart, userInfoEnd := urlUserInfoBounds(urlText)
            if 0 > userInfoEnd {
                return urlText
            }

            return urlText[:authorityStart] + RedactedQueryValue + urlText[userInfoEnd:]
        },
    )

    redacted = sqlDriverDsnUserInfoInText.ReplaceAllString(redacted, "${1}"+RedactedQueryValue+"@${2}")

    return passwordKeyValueInText.ReplaceAllString(redacted, "${1}${2}"+RedactedQueryValue)
}
