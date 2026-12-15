package internal

import (
    "net/url"
    "regexp"
    "strings"
)

/* RedactQueryValuesForDiagnostics keeps a raw query's parameter names, in order, and redacts every value; a name that does not decode redacts the whole query. */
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

/* RedactRefererForDiagnostics keeps a Referer's scheme, host, path and parameter names, dropping the values, the fragment and the user information; one that does not parse is cut at its first "?" or "#". */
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

/* RedactUrlUserInfoForDiagnostics drops everything up to the last "@" of the authority, parsed or not, since a raw "/", "?" or "#" in a password would end the authority early. */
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

        /* a password holding an "@" and then a "/" parses with a host cut out of the password: a later "@" before the query is read as the real end, over-redacting a path that carries one */
        if authorityEnd < len(value) && '/' == value[authorityEnd] && 0 <= strings.IndexByte(value[authorityStart:authorityEnd], '@') {
            pathEnd := len(value)
            if queryIndex := strings.IndexAny(value[authorityEnd:], "?#"); 0 <= queryIndex {
                pathEnd = authorityEnd + queryIndex
            }

            authorityEnd = pathEnd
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

var sqlDriverDsnAddressInText = regexp.MustCompile(`@(?:[A-Za-z0-9]*\(|/)`)

var sqlDriverDsnUserStartInText = regexp.MustCompile(`(?:^|["'=(\[,])[^\s"'=(\[,:/@]+:[^\s]`)

/* sqlDriverDsnUserInfoInText cannot span a password holding a space or a tab; the text is scanned once, each word walked by at most one address, so a long line stays linear */
func redactSpacedSqlDriverDsnUserInfo(text string) string {
    var builder strings.Builder
    consumed := 0
    scannedTo := 0
    lineStart := 0
    lastBlank := -1
    /* walkFloor: every word ending at or before it is known to hold no user start an address could still take */
    walkFloor := 0

    for _, addressBounds := range sqlDriverDsnAddressInText.FindAllStringIndex(text, -1) {
        atIndex := addressBounds[0]

        for index := scannedTo; index < atIndex; index++ {
            switch text[index] {
            case '\r', '\n':
                lineStart = index + 1
                lastBlank = -1
            case ' ', '\t':
                lastBlank = index
            }
        }
        scannedTo = max(scannedTo, atIndex)

        if atIndex < consumed {
            continue
        }

        touchingStart := lineStart
        if lineStart <= lastBlank {
            touchingStart = lastBlank + 1
        }

        touching := text[touchingStart:atIndex]
        if "" == touching || true == strings.HasSuffix(touching, RedactedQueryValue) {
            continue
        }

        userStart := -1
        for wordEnd := touchingStart - 1; wordEnd > lineStart && wordEnd > walkFloor; {
            wordStart := strings.LastIndexAny(text[lineStart:wordEnd], " \t") + 1 + lineStart
            word := text[wordStart:wordEnd]
            if 0 <= strings.Index(word, "://") {
                break
            }

            if userBounds := sqlDriverDsnUserStartInText.FindStringIndex(word); nil != userBounds {
                userStart = wordStart + userBounds[0]
                if 0 < userBounds[1]-userBounds[0] && strings.ContainsRune("\"'=([,", rune(word[userBounds[0]])) {
                    userStart = userStart + 1
                }

                break
            }

            wordEnd = wordStart - 1
        }

        if 0 > userStart || userStart < consumed {
            walkFloor = max(walkFloor, touchingStart-1)

            continue
        }

        builder.WriteString(text[consumed:userStart])
        builder.WriteString(RedactedQueryValue)
        consumed = atIndex
        walkFloor = max(walkFloor, consumed)
    }
    builder.WriteString(text[consumed:])

    return builder.String()
}

var passwordKeyValueInText = regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*password[A-Za-z0-9_.\-]*\s*=\s*)('(?:[^'\\]|\\(?:[\s\S]|$))*(?:'|$)|"(?:[^"\\]|\\(?:[\s\S]|$))*(?:"|$)|[^\s;&'"][^\s;&]*)`)

/* RedactUrlUserInfoInText redacts the user information of every url and go sql dsn, and every password= value, in a free text such as a provider's error message. */
func RedactUrlUserInfoInText(text string) string {
    if 0 > strings.IndexByte(text, '@') && false == containsPasswordWord(text) {
        return text
    }

    var builder strings.Builder
    consumed := 0
    /* the next line break is found once per line, not once per url */
    lineEnd := -1
    for _, matchBounds := range urlInText.FindAllStringIndex(text, -1) {
        if matchBounds[0] < consumed {
            continue
        }

        if lineEnd < matchBounds[1] {
            lineEnd = len(text)
            if lineBreak := strings.IndexAny(text[matchBounds[1]:], "\r\n"); 0 <= lineBreak {
                lineEnd = matchBounds[1] + lineBreak
            }
        }

        urlText := text[matchBounds[0]:matchBounds[1]]
        authorityStart, userInfoEnd := urlTextUserInfoBounds(urlText)
        matchEnd := matchBounds[1]
        if 0 > userInfoEnd {
            cutUserInfoEnd := cutAuthorityUserInfoEnd(text, matchBounds[0]+authorityStart, matchBounds[1], lineEnd)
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
    redacted = redactSpacedSqlDriverDsnUserInfo(redacted)

    return passwordKeyValueInText.ReplaceAllString(redacted, "${1}"+RedactedQueryValue)
}

/* "user:2024/x@host" parses with the host "user:2024" */
func urlTextUserInfoBounds(urlText string) (int, int) {
    authorityStart, userInfoEnd := urlUserInfoBounds(urlText)
    if 0 <= userInfoEnd {
        return authorityStart, userInfoEnd
    }

    if _, parseErr := url.Parse(urlText); nil != parseErr {
        return authorityStart, -1
    }

    authorityLength := strings.IndexAny(urlText[authorityStart:], "/?#")
    if 0 > authorityLength {
        return authorityStart, -1
    }

    authority := urlText[authorityStart : authorityStart+authorityLength]
    if true == strings.HasPrefix(authority, "[") || 0 > strings.IndexByte(authority, ':') {
        return authorityStart, -1
    }

    /* a password of digits and a raw "?" or "#" parses as a port and a query or fragment: its "@" is read up to the next "/" */
    pathEnd := len(urlText)
    if '/' == urlText[authorityStart+authorityLength] {
        if queryIndex := strings.IndexAny(urlText[authorityStart+authorityLength:], "?#"); 0 <= queryIndex {
            pathEnd = authorityStart + authorityLength + queryIndex
        }
    } else if slashIndex := strings.IndexByte(urlText[authorityStart+authorityLength:], '/'); 0 <= slashIndex {
        pathEnd = authorityStart + authorityLength + slashIndex
    }

    atIndex := strings.LastIndex(urlText[authorityStart:pathEnd], "@")
    if 0 > atIndex {
        return authorityStart, -1
    }

    return authorityStart, authorityStart + atIndex
}

/* answers -1 unless the authority holds a ":" and no "@", and an "@" comes later on the same line, which ends at lineEnd; a "/" ending the authority is read as part of a password the cut split when what precedes it is no host and numeric port */
func cutAuthorityUserInfoEnd(text string, authorityStart int, matchEnd int, lineEnd int) int {
    authority := text[authorityStart:matchEnd]
    if 0 <= strings.IndexAny(authority, "?#@") {
        return -1
    }

    if slashIndex := strings.IndexByte(authority, '/'); 0 <= slashIndex {
        if 0 > strings.IndexByte(authority[:slashIndex], ':') || true == isHostAndNumericPort(authority[:slashIndex]) {
            return -1
        }
    } else if 0 > strings.IndexByte(authority, ':') {
        return -1
    }

    rest := text[matchEnd:lineEnd]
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
