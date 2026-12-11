package cron

import (
    "regexp"
    "strings"
    "unicode"

    melodyconfig "github.com/precision-soft/melody/v4/config"
)

/* RedactedArgumentValue stands for the value of a secret flag in the runner's journal line and documents */
const RedactedArgumentValue = "<redacted>"

/* reportedArgumentsOf redacts the value of a flag whose name matches a secret name pattern. */
func reportedArgumentsOf(arguments []string, unredacted bool) []string {
    if nil == arguments || true == unredacted {
        return arguments
    }

    patterns := melodyconfig.DefaultSecretNamePatterns()

    reported := make([]string, 0, len(arguments))
    for index := 0; index < len(arguments); index++ {
        argument := arguments[index]

        if false == strings.HasPrefix(argument, "-") {
            reported = append(reported, redactedUrlUserInfo(argument))

            continue
        }

        name, _, inline := strings.Cut(strings.TrimLeft(argument, "-"), "=")
        if false == flagNameIsSecret(name, patterns) {
            reported = append(reported, redactedUrlUserInfo(argument))

            continue
        }

        if true == inline {
            reported = append(reported, argument[:strings.Index(argument, "=")+1]+RedactedArgumentValue)

            continue
        }

        reported = append(reported, argument)

        /* a value given as the next argument is redacted whatever it begins with: a random secret starts with - one time in 64, and a flag taken for a value is only hidden */
        if index+1 < len(arguments) {
            reported = append(reported, RedactedArgumentValue)
            index = index + 1
        }
    }

    return reported
}

/* a flag names the last words of a key: --dsn is read as *_DSN and --accessKey as *_ACCESS_KEY */
func flagNameIsSecret(name string, patterns []string) bool {
    key := strings.NewReplacer("-", "_", ".", "_").Replace(strings.ToUpper(splitCamelCaseFlagName(name)))
    if "" == key {
        return false
    }

    key = "_" + key

    for _, pattern := range patterns {
        if true == secretPatternMatches(pattern, key) {
            return true
        }
    }

    return false
}

/* splitCamelCaseFlagName puts a _ at every camelCase boundary, a lower letter before an upper one and the last upper letter of an acronym before a lower one, as the configuration splits a key's words */
func splitCamelCaseFlagName(name string) string {
    characters := []rune(name)
    var builder strings.Builder
    builder.Grow(len(name) + 4)

    for index, character := range characters {
        if 0 < index && true == unicode.IsUpper(character) {
            previous := characters[index-1]
            acronymEnd := true == unicode.IsUpper(previous) && index+1 < len(characters) && true == unicode.IsLower(characters[index+1])
            if true == unicode.IsLower(previous) || true == acronymEnd {
                builder.WriteRune('_')
            }
        }

        builder.WriteRune(character)
    }

    return builder.String()
}

/* secretPatternMatches matches the default patterns' form: a literal with an optional leading and trailing * */
func secretPatternMatches(pattern string, key string) bool {
    leading := strings.HasPrefix(pattern, "*")
    trailing := strings.HasSuffix(pattern, "*") && 1 < len(pattern)
    literal := strings.TrimSuffix(strings.TrimPrefix(pattern, "*"), "*")

    switch {
    case true == leading && true == trailing:
        return strings.Contains(key, literal)
    case true == leading:
        return strings.HasSuffix(key, literal)
    case true == trailing:
        return strings.HasPrefix(key, literal)
    default:
        return key == literal
    }
}

/* urlUserInfoPattern reaches from a url's scheme to the last @ of the argument, so a password holding an @, a / or a ? is cut whole; a host or path before an @ of the query is cut with it */
var urlUserInfoPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)\S*@`)

/* redactedUrlUserInfo writes the user information of every url in an argument as RedactedArgumentValue, whatever flag carries it, a positional argument included */
func redactedUrlUserInfo(argument string) string {
    return urlUserInfoPattern.ReplaceAllString(argument, "${1}"+RedactedArgumentValue+"@")
}
