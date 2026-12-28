package translation

import (
    "encoding/json"
    "fmt"
    "math"
    "reflect"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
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

    return stringifyParameter(plainParameter(value))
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

    keyword := stringifyParameter(plainParameter(value))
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

    value = plainParameter(value)

    selectors := parseSelectors(style)

    number, hasNumber := toFloat(value)
    if false == hasNumber {
        /* a value that is no number selects other and # writes its text, as a plain placeholder would, so a wrong parameter stays visible */
        if block, found := selectors["other"]; true == found {
            return interpolate(block, parameters, locale, stringifyParameter(value), true, depth+1)
        }

        return ""
    }

    pound := formatPoundValue(value, number)

    if block, found := selectors["="+pound]; true == found {
        return interpolate(block, parameters, locale, pound, true, depth+1)
    }

    category := pluralCategory(locale, pluralCategoryNumber(pound, number))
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

/* ValidatePattern reports the first select or plural of a message pattern that is malformed, with its rune offset and the reason. */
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
    patternDefectKeywordWithoutBlock  = "a selector keyword has no block"
    patternDefectBlockWithoutKeyword  = "a selector block has no keyword"
    patternDefectWithoutOther         = "a select or plural has no other block"
    patternDefectNestedTooDeep        = "a select or plural is nested deeper than 32 levels"
    patternDefectUnclosedQuote        = "an apostrophe before # in a plural block must be '#' or ''#"
    patternDefectRepeatedKeyword      = "a selector keyword appears twice in one select or plural"
    patternDefectUnknownPluralKeyword = "a plural keyword is neither a plural category (zero, one, two, few, many, other) nor =N with N written as the number renders"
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
        return findSelectorDefect(style, styleOffset, openOffset, depth, true, true)
    case "select":
        return findSelectorDefect(style, styleOffset, openOffset, depth, inPlural, false)
    default:
        return nil
    }
}

/* isPluralKeyword answers a CLDR plural category, or =N whose N is the text # writes for that number, the only text an exact block is matched against */
func isPluralKeyword(keyword string) bool {
    switch keyword {
    case "zero", "one", "two", "few", "many", "other":
        return true
    }

    exact, isExact := strings.CutPrefix(keyword, "=")
    if false == isExact {
        return false
    }

    number, isNumber := toFloat(exact)

    return true == isNumber && exact == formatPoundValue(exact, number)
}

func findSelectorDefect(style []rune, base int, argumentOffset int, depth int, inPlural bool, isPlural bool) *patternDefect {
    if depth+1 > maxInterpolationDepth {
        return &patternDefect{offset: argumentOffset, reason: patternDefectNestedTooDeep}
    }

    hasOther := false
    /* the last of two blocks under one keyword would win silently, as a repeated message id would */
    seenKeywords := make(map[string]struct{})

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

        if _, repeated := seenKeywords[keyword]; true == repeated {
            return &patternDefect{offset: base + keywordStart, reason: patternDefectRepeatedKeyword}
        }

        /* a block no number can select would never render */
        if true == isPlural && false == isPluralKeyword(keyword) {
            return &patternDefect{offset: base + keywordStart, reason: patternDefectUnknownPluralKeyword}
        }
        seenKeywords[keyword] = struct{}{}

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

/* maxParameterPointerHops bounds the walk over a named pointer type that dereferences to itself */
const maxParameterPointerHops = 8

/* plainParameter answers the value a pointer names, nil for a nil one, and a named number or text as its basic kind; a type that writes itself is left as it is. */
func plainParameter(value any) any {
    reflected := reflect.ValueOf(value)

    for hops := 0; reflect.Ptr == reflected.Kind() || reflect.Interface == reflected.Kind(); hops++ {
        if true == reflected.IsNil() {
            return nil
        }

        _, namesJsonNumber := reflected.Interface().(*json.Number)
        if (true == writesItself(reflected) && false == namesJsonNumber) || maxParameterPointerHops <= hops {
            return reflected.Interface()
        }

        reflected = reflected.Elem()
    }

    if false == reflected.IsValid() {
        return nil
    }

    if true == writesItself(reflected) {
        return reflected.Interface()
    }

    switch reflected.Kind() {
    case reflect.String:
        return reflected.String()
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
        return reflected.Int()
    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
        return reflected.Uint()
    case reflect.Float32:
        return float32(reflected.Float())
    case reflect.Float64:
        return reflected.Float()
    }

    return reflected.Interface()
}

func writesItself(value reflect.Value) bool {
    switch value.Interface().(type) {
    case fmt.Formatter, fmt.Stringer, error:
        return true
    }

    return false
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
        /* the digits json.Decoder kept are read as the string door reads them */
        return formatPoundValue(string(typed), number)
    case string:
        /* past 2^53 the integer's own digits, which the float would round, written without a plus sign or leading zeros; a fraction is written from the float */
        if canonical, isInteger := canonicalIntegerText(strings.TrimSpace(typed)); maxExactInteger <= math.Abs(number) && true == isInteger {
            return canonical
        }

        return formatNumber(number)
    case float32:
        return strconv.FormatFloat(float64(typed), 'f', -1, 32)
    default:
        return formatNumber(number)
    }
}

/* the plural rules read at most the last six digits and whether the number is large, so past 2^53 a stand-in carrying both keeps the category exact */
func pluralCategoryNumber(pound string, number float64) float64 {
    if maxExactInteger > math.Abs(number) {
        return number
    }

    digits := strings.TrimPrefix(pound, "-")
    if 6 > len(digits) || false == isAllDigits(digits) {
        return number
    }

    lastSixDigits, _ := strconv.Atoi(digits[len(digits)-6:])

    return 1_000_000 + float64(lastSixDigits)
}

/* canonicalIntegerText answers a signed decimal integer as formatNumber would write it, the plus sign and the leading zeros dropped */
func canonicalIntegerText(text string) (string, bool) {
    sign := ""
    digits := text
    if true == strings.HasPrefix(digits, "-") {
        sign = "-"
        digits = digits[1:]
    } else if true == strings.HasPrefix(digits, "+") {
        digits = digits[1:]
    }

    if "" == digits || false == isAllDigits(digits) {
        return "", false
    }

    digits = strings.TrimLeft(digits, "0")
    if "" == digits {
        return "0", true
    }

    return sign + digits, true
}

func isAllDigits(text string) bool {
    for _, character := range text {
        if '0' > character || '9' < character {
            return false
        }
    }

    return true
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
        return finiteNumber(float64(typed))
    case float64:
        return finiteNumber(typed)
    case json.Number:
        /* the decimal grammar of the string door, so "1e3" and "0x10" stay text whichever door hands them */
        return toFloat(string(typed))
    case string:
        /* the decimal grammar of the other numeric doors: "Inf", "NaN", "0x10" and "1e3" are text, not numbers */
        parsed, _, parseErr := internal.Float64(typed, "plural")
        if nil != parseErr {
            return 0, false
        }
        return parsed, true
    default:
        return 0, false
    }
}

/* finiteNumber answers NaN and the infinities as no count, as the text "NaN" is none */
func finiteNumber(number float64) (float64, bool) {
    if true == math.IsNaN(number) || true == math.IsInf(number, 0) {
        return 0, false
    }

    return number, true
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
