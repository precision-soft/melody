package translation

import (
    "encoding/json"
    "fmt"
    "math"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* maxInterpolationDepth bounds the nesting of plural and select blocks a message renders: a cycle guard, since every level is a recursion on the goroutine stack and no translated sentence nests a tenth as deep, so no deployment tunes it. */
const maxInterpolationDepth = 32

func formatMessage(pattern string, parameters map[string]any, locale string) string {
    return interpolate([]rune(pattern), parameters, locale, "", false, 0)
}

func interpolate(runes []rune, parameters map[string]any, locale string, pound string, inPlural bool, depth int) string {
    if depth > maxInterpolationDepth {
        return string(runes)
    }

    var builder strings.Builder

    index := 0
    for index < len(runes) {
        current := runes[index]

        if '#' == current && true == inPlural {
            builder.WriteString(pound)
            index++
            continue
        }

        if '\'' == current && true == inPlural {
            if quoted, width := pluralQuote(runes, index); 0 < width {
                builder.WriteString(quoted)
                index += width
                continue
            }
        }

        if '{' != current {
            builder.WriteRune(current)
            index++
            continue
        }

        closeIndex := matchingBrace(runes, index)
        if -1 == closeIndex {
            builder.WriteRune(current)
            index++
            continue
        }

        builder.WriteString(evaluateArgument(runes[index+1:closeIndex], parameters, locale, pound, inPlural, depth))
        index = closeIndex + 1
    }

    return builder.String()
}

/* pluralQuote reads the apostrophe quoting of a plural branch at index: '#' is a literal #, '' a literal apostrophe; any other apostrophe is text. It answers the text and the runes it spans, a width of zero when nothing is quoted there. */
func pluralQuote(runes []rune, index int) (string, int) {
    if index+1 < len(runes) && '\'' == runes[index+1] {
        return "'", 2
    }

    if index+2 < len(runes) && '#' == runes[index+1] && '\'' == runes[index+2] {
        return "#", 3
    }

    return "", 0
}

func matchingBrace(runes []rune, openIndex int) int {
    depth := 0
    for index := openIndex; index < len(runes); index++ {
        if '{' == runes[index] {
            depth++
        } else if '}' == runes[index] {
            depth--
            if 0 == depth {
                return index
            }
        }
    }

    return -1
}

func evaluateArgument(inner []rune, parameters map[string]any, locale string, pound string, inPlural bool, depth int) string {
    name, remainder, hasType := splitFirstComma(inner)
    trimmedName := strings.TrimSpace(string(name))

    if false == hasType {
        return stringifyArgument(trimmedName, parameters)
    }

    argType, style, hasStyle := splitFirstComma(remainder)
    trimmedType := strings.TrimSpace(string(argType))

    if false == hasStyle {
        return stringifyArgument(trimmedName, parameters)
    }

    switch trimmedType {
    case "plural":
        return evaluatePlural(trimmedName, style, parameters, locale, depth)
    case "select":
        return evaluateSelect(trimmedName, style, parameters, locale, pound, inPlural, depth)
    default:
        return stringifyArgument(trimmedName, parameters)
    }
}

/* stringifyArgument renders a plain placeholder, keeping an absent parameter visible as the placeholder itself, so a renamed parameter key cannot silently drop a value. A parameter present with a nil value renders empty. */
func stringifyArgument(name string, parameters map[string]any) string {
    value, exists := parameters[name]
    if false == exists {
        return absentParameterPlaceholder(name)
    }

    return stringifyParameter(value)
}

/* absentParameterPlaceholder is the one spelling of an absent parameter, shared by the plain placeholder and the plural and select arguments. */
func absentParameterPlaceholder(name string) string {
    return "{" + name + "}"
}

func evaluateSelect(name string, style []rune, parameters map[string]any, locale string, pound string, inPlural bool, depth int) string {
    value, exists := parameters[name]
    if false == exists {
        return absentParameterPlaceholder(name)
    }

    selectors := parseSelectors(style)

    keyword := stringifyParameter(value)
    block, found := selectors[keyword]
    if false == found {
        block, found = selectors["other"]
    }

    if false == found {
        return ""
    }

    return interpolate(block, parameters, locale, pound, inPlural, depth+1)
}

func evaluatePlural(name string, style []rune, parameters map[string]any, locale string, depth int) string {
    value, exists := parameters[name]
    if false == exists {
        return absentParameterPlaceholder(name)
    }

    selectors := parseSelectors(style)

    number, hasNumber := toFloat(value)
    if false == hasNumber {
        /* a value that is no number selects other and # writes its text, as a plain placeholder would, so a wrong parameter stays visible */
        if block, found := selectors["other"]; true == found {
            return interpolate(block, parameters, locale, stringifyParameter(value), true, depth+1)
        }

        return ""
    }

    pound := formatPoundValue(parameters[name], number)

    if block, found := selectors["="+pound]; true == found {
        return interpolate(block, parameters, locale, pound, true, depth+1)
    }

    category := pluralCategory(locale, number)
    if block, found := selectors[category]; true == found {
        return interpolate(block, parameters, locale, pound, true, depth+1)
    }

    if block, found := selectors["other"]; true == found {
        return interpolate(block, parameters, locale, pound, true, depth+1)
    }

    return ""
}

func parseSelectors(style []rune) map[string][]rune {
    selectors := make(map[string][]rune)

    index := 0
    for index < len(style) {
        for index < len(style) && true == isSpace(style[index]) {
            index++
        }

        if index >= len(style) {
            break
        }

        keywordStart := index
        for index < len(style) && false == isSpace(style[index]) && '{' != style[index] {
            index++
        }
        keyword := string(style[keywordStart:index])

        for index < len(style) && true == isSpace(style[index]) {
            index++
        }

        if index >= len(style) || '{' != style[index] {
            break
        }

        closeIndex := matchingBrace(style, index)
        if -1 == closeIndex {
            break
        }

        if "" != keyword {
            selectors[keyword] = style[index+1 : closeIndex]
        }

        index = closeIndex + 1
    }

    return selectors
}

/* ValidatePattern reports the first select or plural of a message pattern whose style is not keyword-and-block pairs ending with an other block, with its rune offset and the reason; nil when every select and plural is keyword-and-block pairs with an other block and every apostrophe before # in a plural block is '#' or ''#. A select or plural nested deeper than the 32 levels Translate renders, the level whose blocks it would write as raw text, is reported at its own offset. Inside a plural block an apostrophe followed by # that no apostrophe closes is reported at its offset, since '#' is the quoted literal there. A lone brace in plain text and an unknown argument type are not refused: they render visibly. */
func ValidatePattern(pattern string) error {
    defect := findPatternDefect([]rune(pattern), 0)
    if nil == defect {
        return nil
    }

    return exception.NewError(
        "translation message pattern is malformed",
        exceptioncontract.Context{"offset": defect.offset, "reason": defect.reason},
        nil,
    )
}

const (
    patternDefectKeywordWithoutBlock = "a selector keyword has no block"
    patternDefectBlockWithoutKeyword = "a selector block has no keyword"
    patternDefectWithoutOther        = "a select or plural has no other block"
    patternDefectNestedTooDeep       = "a select or plural is nested deeper than 32 levels"
    patternDefectUnclosedQuote       = "an apostrophe before # in a plural block must be '#' or ''#"
)

type patternDefect struct {
    offset int
    reason string
}

/* findPatternDefect walks the arguments the way interpolate does, so an unmatched brace is plain text here too; base is the rune offset of runes within the whole pattern. */
func findPatternDefect(runes []rune, base int) *patternDefect {
    return findPatternDefectAtDepth(runes, base, 0, false)
}

/* depth is the one interpolate renders runes at, so a selector whose blocks it would render past maxInterpolationDepth is refused; inPlural is whether interpolate reads the quoting there */
func findPatternDefectAtDepth(runes []rune, base int, depth int, inPlural bool) *patternDefect {
    index := 0
    for index < len(runes) {
        if '\'' == runes[index] && true == inPlural {
            if _, width := pluralQuote(runes, index); 0 < width {
                index += width
                continue
            }

            if index+1 < len(runes) && '#' == runes[index+1] {
                return &patternDefect{offset: base + index, reason: patternDefectUnclosedQuote}
            }
        }

        if '{' != runes[index] {
            index++
            continue
        }

        closeIndex := matchingBrace(runes, index)
        if -1 == closeIndex {
            index++
            continue
        }

        if defect := findArgumentDefect(runes[index+1:closeIndex], base+index, depth, inPlural); nil != defect {
            return defect
        }

        index = closeIndex + 1
    }

    return nil
}

func findArgumentDefect(inner []rune, openOffset int, depth int, inPlural bool) *patternDefect {
    name, remainder, hasType := splitFirstComma(inner)
    if false == hasType {
        return nil
    }

    argType, style, hasStyle := splitFirstComma(remainder)
    if false == hasStyle {
        return nil
    }

    styleOffset := openOffset + 1 + len(name) + 1 + len(argType) + 1

    switch strings.TrimSpace(string(argType)) {
    case "plural":
        return findSelectorDefect(style, styleOffset, openOffset, depth, true)
    case "select":
        return findSelectorDefect(style, styleOffset, openOffset, depth, inPlural)
    default:
        return nil
    }
}

func findSelectorDefect(style []rune, base int, argumentOffset int, depth int, inPlural bool) *patternDefect {
    if depth+1 > maxInterpolationDepth {
        return &patternDefect{offset: argumentOffset, reason: patternDefectNestedTooDeep}
    }

    hasOther := false

    index := 0
    for index < len(style) {
        for index < len(style) && true == isSpace(style[index]) {
            index++
        }

        if index >= len(style) {
            break
        }

        keywordStart := index
        for index < len(style) && false == isSpace(style[index]) && '{' != style[index] {
            index++
        }
        keyword := string(style[keywordStart:index])

        for index < len(style) && true == isSpace(style[index]) {
            index++
        }

        if "" == keyword {
            return &patternDefect{offset: base + index, reason: patternDefectBlockWithoutKeyword}
        }

        if index >= len(style) || '{' != style[index] {
            return &patternDefect{offset: base + keywordStart, reason: patternDefectKeywordWithoutBlock}
        }

        /* unreachable while the argument's braces are matched by depth, kept so a change there cannot slice past the style */
        closeIndex := matchingBrace(style, index)
        if -1 == closeIndex {
            return &patternDefect{offset: base + keywordStart, reason: patternDefectKeywordWithoutBlock}
        }

        if "other" == keyword {
            hasOther = true
        }

        if defect := findPatternDefectAtDepth(style[index+1:closeIndex], base+index+1, depth+1, inPlural); nil != defect {
            return defect
        }

        index = closeIndex + 1
    }

    if false == hasOther {
        return &patternDefect{offset: argumentOffset, reason: patternDefectWithoutOther}
    }

    return nil
}

func splitFirstComma(value []rune) ([]rune, []rune, bool) {
    for index := 0; index < len(value); index++ {
        if ',' == value[index] {
            return value[:index], value[index+1:], true
        }
    }

    return value, nil, false
}

func isSpace(value rune) bool {
    return ' ' == value || '\t' == value || '\n' == value || '\r' == value
}

func stringifyParameter(value any) string {
    if nil == value {
        return ""
    }

    switch typed := value.(type) {
    case string:
        return typed
    case bool:
        return strconv.FormatBool(typed)
    case int:
        return strconv.Itoa(typed)
    case int64:
        return strconv.FormatInt(typed, 10)
    case float64:
        return formatNumber(typed)
    default:
        return fmt.Sprintf("%v", typed)
    }
}

func formatPoundValue(raw any, number float64) string {
    switch typed := raw.(type) {
    case int:
        return strconv.FormatInt(int64(typed), 10)
    case int8:
        return strconv.FormatInt(int64(typed), 10)
    case int16:
        return strconv.FormatInt(int64(typed), 10)
    case int32:
        return strconv.FormatInt(int64(typed), 10)
    case int64:
        return strconv.FormatInt(typed, 10)
    case uint:
        return strconv.FormatUint(uint64(typed), 10)
    case uint8:
        return strconv.FormatUint(uint64(typed), 10)
    case uint16:
        return strconv.FormatUint(uint64(typed), 10)
    case uint32:
        return strconv.FormatUint(uint64(typed), 10)
    case uint64:
        return strconv.FormatUint(typed, 10)
    case json.Number:
        return typed.String()
    case float32:
        return strconv.FormatFloat(float64(typed), 'f', -1, 32)
    default:
        return formatNumber(number)
    }
}

func toFloat(value any) (float64, bool) {
    switch typed := value.(type) {
    case int:
        return float64(typed), true
    case int8:
        return float64(typed), true
    case int16:
        return float64(typed), true
    case int32:
        return float64(typed), true
    case int64:
        return float64(typed), true
    case uint:
        return float64(typed), true
    case uint8:
        return float64(typed), true
    case uint16:
        return float64(typed), true
    case uint32:
        return float64(typed), true
    case uint64:
        return float64(typed), true
    case float32:
        return float64(typed), true
    case float64:
        return typed, true
    case json.Number:
        parsed, parseErr := typed.Float64()
        if nil != parseErr {
            return 0, false
        }
        return parsed, true
    case string:
        parsed, parseErr := strconv.ParseFloat(typed, 64)
        if nil != parseErr {
            return 0, false
        }
        return parsed, true
    default:
        return 0, false
    }
}

const maxExactInteger = 9007199254740992.0

func formatNumber(value float64) string {
    if true == math.IsNaN(value) || true == math.IsInf(value, 0) {
        return strconv.FormatFloat(value, 'f', -1, 64)
    }

    if value == math.Trunc(value) && value >= -maxExactInteger && value <= maxExactInteger {
        return strconv.FormatInt(int64(value), 10)
    }

    return strconv.FormatFloat(value, 'f', -1, 64)
}
