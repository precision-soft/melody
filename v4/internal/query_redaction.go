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

/* RedactUrlUserInfoInText replaces with RedactedQueryValue the user information of every url, of every go sql driver dsn and the value of every password= pair an error message or another free text carries, so a password a provider's error quotes is not shown; a url's user information is read as RedactUrlUserInfoForDiagnostics reads it. A url cut inside its authority by a space, a quote or an angle bracket a password holds runs on to the "@" that follows it, and a parsed url whose host carries a port and whose path holds an "@" is read as a user:digits password. A text holding neither an "@" nor the word password is answered unchanged. */
func RedactUrlUserInfoInText(text string) string {
    if 0 > strings.IndexByte(text, '@') && false == containsPasswordWord(text) {
        return text
    }

    var builder strings.Builder
    consumed := 0
    for _, matchBounds := range urlInText.FindAllStringIndex(text, -1) {
        if matchBounds[0] < consumed {
            continue
        }

        urlText := text[matchBounds[0]:matchBounds[1]]
        authorityStart, userInfoEnd := urlTextUserInfoBounds(urlText)
        matchEnd := matchBounds[1]
        if 0 > userInfoEnd {
            cutUserInfoEnd := cutAuthorityUserInfoEnd(text, matchBounds[0]+authorityStart, matchBounds[1])
            if 0 > cutUserInfoEnd {
                continue
            }

            builder.WriteString(text[consumed : matchBounds[0]+authorityStart])
            builder.WriteString(RedactedQueryValue)
            consumed = cutUserInfoEnd

            continue
        }

        builder.WriteString(text[consumed : matchBounds[0]+authorityStart])
        builder.WriteString(RedactedQueryValue)
        builder.WriteString(urlText[userInfoEnd:])
        consumed = matchEnd
    }
    builder.WriteString(text[consumed:])
    redacted := builder.String()

    redacted = sqlDriverDsnUserInfoInText.ReplaceAllString(redacted, "${1}"+RedactedQueryValue+"@${2}")

    return passwordKeyValueInText.ReplaceAllString(redacted, "${1}${2}"+RedactedQueryValue)
}

/* urlTextUserInfoBounds reads the user information of an url found in a text as urlUserInfoBounds does, and also ends it at the last "@" of the path of a parsed url whose host carries a port, since "user:2024/x@host" parses with the host "user:2024" */
func urlTextUserInfoBounds(urlText string) (int, int) {
    authorityStart, userInfoEnd := urlUserInfoBounds(urlText)
    if 0 <= userInfoEnd {
        return authorityStart, userInfoEnd
    }

    if _, parseErr := url.Parse(urlText); nil != parseErr {
        return authorityStart, -1
    }

    authorityLength := strings.IndexAny(urlText[authorityStart:], "/?#")
    if 0 > authorityLength || '/' != urlText[authorityStart+authorityLength] {
        return authorityStart, -1
    }

    authority := urlText[authorityStart : authorityStart+authorityLength]
    if true == strings.HasPrefix(authority, "[") || 0 > strings.IndexByte(authority, ':') {
        return authorityStart, -1
    }

    pathEnd := len(urlText)
    if queryIndex := strings.IndexAny(urlText[authorityStart+authorityLength:], "?#"); 0 <= queryIndex {
        pathEnd = authorityStart + authorityLength + queryIndex
    }

    atIndex := strings.LastIndex(urlText[authorityStart:pathEnd], "@")
    if 0 > atIndex {
        return authorityStart, -1
    }

    return authorityStart, authorityStart + atIndex
}

/* cutAuthorityUserInfoEnd answers where the user information of an url the text pattern cut inside its authority ends: the url carries no "@", its authority holds a ":" and no path follows it, and an "@" comes later on the same line, before another url, in the next word when the authority reads as a host and a numeric port; the user information then runs to the last "@" of the word holding that "@". It answers -1 for any other url. */
func cutAuthorityUserInfoEnd(text string, authorityStart int, matchEnd int) int {
    authority := text[authorityStart:matchEnd]
    if 0 > strings.IndexByte(authority, ':') || 0 <= strings.IndexAny(authority, "/?#@") {
        return -1
    }

    rest := text[matchEnd:]
    if lineEnd := strings.IndexAny(rest, "\r\n"); 0 <= lineEnd {
        rest = rest[:lineEnd]
    }
    if nextUrl := strings.Index(rest, "://"); 0 <= nextUrl {
        rest = rest[:nextUrl]
    }

    atIndex := strings.IndexByte(rest, '@')
    if 0 > atIndex {
        return -1
    }

    /* an authority of a host and a numeric port is a whole url: only an "@" in the very next word reads it as a password the cut split, so a later address on the line is left alone */
    if true == isHostAndNumericPort(authority) && 0 <= strings.IndexAny(strings.TrimLeft(rest[:atIndex], " \t"), " \t") {
        return -1
    }

    wordEnd := len(rest)
    if spaceIndex := strings.IndexAny(rest[atIndex:], " \t"); 0 <= spaceIndex {
        wordEnd = atIndex + spaceIndex
    }

    return matchEnd + strings.LastIndex(rest[:wordEnd], "@")
}

func isHostAndNumericPort(authority string) bool {
    colonIndex := strings.LastIndexByte(authority, ':')
    if 0 >= colonIndex || len(authority)-1 == colonIndex {
        return false
    }

    for _, character := range authority[colonIndex+1:] {
        if '0' > character || '9' < character {
            return false
        }
    }

    return true
}

/* containsPasswordWord answers whether the text holds the word password in any letter case, without allocating */
func containsPasswordWord(text string) bool {
    const word = "password"

    for index := 0; index+len(word) <= len(text); index = index + 1 {
        if true == strings.EqualFold(text[index:index+len(word)], word) {
            return true
        }
    }

    return false
}
