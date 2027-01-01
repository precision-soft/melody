package translation

import (
    "time"
    "encoding/json"
    "math"
    "math/rand"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    translationcontract "github.com/precision-soft/melody/v4/translation/contract"
)

func TestInterpolate_PoundStaysBoundThroughNestedSelect(t *testing.T) {
    pattern := "{count, plural, other {{gender, select, female {# guests (she)} other {# guests}}}}"

    result := formatMessage(pattern, map[string]any{"count": 3, "gender": "female"}, "en")
    if "3 guests (she)" != result {
        t.Fatalf("expected # to stay bound to the enclosing plural inside a nested select, got %q", result)
    }

    other := formatMessage(pattern, map[string]any{"count": 5, "gender": "robot"}, "en")
    if "5 guests" != other {
        t.Fatalf("expected the nested select other branch to substitute #, got %q", other)
    }
}

func TestEvaluatePlural_PoundFloat32MatchesPlaceholder(t *testing.T) {
    pattern := "{value, plural, other {# km}}"

    result := formatMessage(pattern, map[string]any{"value": float32(0.1)}, "en")
    if "0.1 km" != result {
        t.Fatalf("expected the `#` substitution to render float32 with shortest representation like {value}, got %q", result)
    }
}

func TestEvaluatePlural_PoundPreservesLargeIntegerPrecision(t *testing.T) {
    pattern := "{count, plural, other {# items}}"

    cases := []struct {
        name     string
        value    any
        expected string
    }{
        {name: "int64 above 2^53", value: int64(9007199254740993), expected: "9007199254740993 items"},
        {name: "uint64 above 2^53", value: uint64(9007199254740993), expected: "9007199254740993 items"},
        {name: "json.Number above 2^53", value: json.Number("9007199254740993"), expected: "9007199254740993 items"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            result := formatMessage(pattern, map[string]any{"count": testCase.value}, "en")
            if testCase.expected != result {
                t.Fatalf("count=%v (%T): expected %q, got %q (the `#` substitution must render the exact integer, not the float64-rounded value)", testCase.value, testCase.value, testCase.expected, result)
            }
        })
    }
}

func TestEvaluatePlural_PastTwoToTheFiftyThirdKeepsItsDigitsAndItsCategory(t *testing.T) {
    pattern := "{count, plural, one {# item} few {# items few} other {# items}}"

    for _, scenario := range []struct {
        locale   string
        value    any
        expected string
    }{
        {"en", "9007199254740993", "9007199254740993 items"},
        {"ru", int64(9007199254741001), "9007199254741001 item"},
        {"ru", "9007199254741001", "9007199254741001 item"},
        {"ro", math.NaN(), "NaN items"},
        {"ro", float32(math.Inf(1)), "+Inf items"},
        {"ro", json.Number("NaN"), "NaN items"},
        {"en", "+9007199254740993", "9007199254740993 items"},
        {"ru", "009007199254741001", "9007199254741001 item"},
    } {
        if result := formatMessage(pattern, map[string]any{"count": scenario.value}, scenario.locale); scenario.expected != result {
            t.Fatalf("%s %v (%T): expected %q, got %q", scenario.locale, scenario.value, scenario.value, scenario.expected, result)
        }
    }
}

func TestEvaluatePlural_AnExactSelectorMatchesASignedOrZeroPaddedIntegerPastTwoToTheFiftyThird(t *testing.T) {
    pattern := "{count, plural, =9007199254740993 {exactly} other {# items}}"

    for _, value := range []string{"9007199254740993", "+9007199254740993", "009007199254740993"} {
        if result := formatMessage(pattern, map[string]any{"count": value}, "en"); "exactly" != result {
            t.Fatalf("%q: expected the exact selector, got %q", value, result)
        }
    }
}

func TestEvaluatePlural_JsonNumberSelectsCategory(t *testing.T) {
    pattern := "{count, plural, one {# message} other {# messages}}"

    cases := []struct {
        name     string
        value    any
        expected string
    }{
        {name: "json.Number one", value: json.Number("1"), expected: "1 message"},
        {name: "json.Number other", value: json.Number("5"), expected: "5 messages"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            result := formatMessage(pattern, map[string]any{"count": testCase.value}, "en")
            if testCase.expected != result {
                t.Fatalf("count=%v (%T): expected %q, got %q (toFloat must accept json.Number, the type json.Decoder produces with UseNumber)", testCase.value, testCase.value, testCase.expected, result)
            }
        })
    }
}

func TestEvaluatePlural_NonStandardNumericTypesSelectCategory(t *testing.T) {
    pattern := "{count, plural, one {# message} other {# messages}}"

    cases := []struct {
        name     string
        value    any
        expected string
    }{
        {name: "int8", value: int8(1), expected: "1 message"},
        {name: "int16", value: int16(1), expected: "1 message"},
        {name: "int32", value: int32(1), expected: "1 message"},
        {name: "uint", value: uint(1), expected: "1 message"},
        {name: "uint32", value: uint32(1), expected: "1 message"},
        {name: "float32", value: float32(1), expected: "1 message"},
        {name: "int32 plural", value: int32(5), expected: "5 messages"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            result := formatMessage(pattern, map[string]any{"count": testCase.value}, "en")
            if testCase.expected != result {
                t.Fatalf("count=%v (%T): expected %q, got %q (toFloat must accept the same numeric kinds the placeholder renderer does)", testCase.value, testCase.value, testCase.expected, result)
            }
        })
    }
}

func TestFormatMessage_AbsentParameterRendersTheVisiblePlaceholder(t *testing.T) {
    if rendered := formatMessage("Hello, {name}!", nil, "en"); "Hello, {name}!" != rendered {
        t.Fatalf("expected the absent parameter to stay visible, got %q", rendered)
    }

    if rendered := formatMessage("Hello, {name}!", map[string]any{"other": 1}, "en"); "Hello, {name}!" != rendered {
        t.Fatalf("expected the absent parameter to stay visible beside present ones, got %q", rendered)
    }
}

func TestFormatMessage_PresentNilParameterStillRendersEmpty(t *testing.T) {
    if rendered := formatMessage("Hello, {name}!", map[string]any{"name": nil}, "en"); "Hello, !" != rendered {
        t.Fatalf("expected the explicit nil to render empty, got %q", rendered)
    }
}

func TestValidatePattern_RefusesASelectOrPluralThatIsNotKeywordAndBlockPairs(t *testing.T) {
    cases := []struct {
        name    string
        pattern string
        offset  int
        reason  string
    }{
        {name: "a keyword without a block drops the selectors after it", pattern: "{g, select, male {he} female other {they}}", offset: 22, reason: patternDefectKeywordWithoutBlock},
        {name: "a trailing keyword without a block", pattern: "{n, plural, one {# item} other}", offset: 25, reason: patternDefectKeywordWithoutBlock},
        {name: "a block without a keyword", pattern: "{g, select, {x} other {y}}", offset: 12, reason: patternDefectBlockWithoutKeyword},
        {name: "a select without other", pattern: "{g, select, male {he}}", offset: 0, reason: patternDefectWithoutOther},
        {name: "a plural repeating a keyword", pattern: "{n, plural, one {a} one {b} other {c}}", offset: 20, reason: patternDefectRepeatedKeyword},
        {name: "a select with two other blocks", pattern: "{g, select, other {a} other {b}}", offset: 22, reason: patternDefectRepeatedKeyword},
        {name: "a plural without other", pattern: "You have {n, plural, one {# item}}", offset: 9, reason: patternDefectWithoutOther},
        {name: "a nested select inside a plural", pattern: "{n, plural, other {{g, select, male {he}}}}", offset: 19, reason: patternDefectWithoutOther},
        {name: "a keyword without a block in a nested block", pattern: "{n, plural, other {{g, select, male other {x}}}}", offset: 31, reason: patternDefectKeywordWithoutBlock},
        {name: "the offset counts runes, not bytes", pattern: "ăîș {g, select, male {el}}", offset: 4, reason: patternDefectWithoutOther},
        {name: "a multi-byte argument name counts as runes in the style offset", pattern: "{ă, select, é {x} bad other {y}}", offset: 18, reason: patternDefectKeywordWithoutBlock},
        {name: "a block without a keyword in a nested block after a multi-byte rune", pattern: "{n, plural, other {é {g, select, {x} other {y}}}}", offset: 33, reason: patternDefectBlockWithoutKeyword},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            validateErr := ValidatePattern(testCase.pattern)
            if nil == validateErr {
                t.Fatalf("expected %q refused", testCase.pattern)
            }

            context := exception.FromError(validateErr).Context()
            if testCase.offset != context["offset"] || testCase.reason != context["reason"] {
                t.Fatalf("expected offset %d reason %q, got %v", testCase.offset, testCase.reason, context)
            }
        })
    }
}

func TestValidatePattern_AdmitsWhatTranslateRendersWhole(t *testing.T) {
    patterns := []string{
        "plain text",
        "Hello, {name}!",
        "open { brace",
        "close } brace",
        "{g, select, male {he} other {they}",
        "{g, unknown, a {x}}",
        "{count, plural}",
        "{count, plural, =0 {No messages} one {# message} other {# messages}}",
        "{count, plural, other {{gender, select, female {# guests (she)} other {# guests}}}}",
        "{g, select, male{he} other{they}}",
        "{g, select,\n    male {he}\n    other {they}\n}",
    }

    for _, pattern := range patterns {
        if validateErr := ValidatePattern(pattern); nil != validateErr {
            t.Fatalf("expected %q admitted, got %v", pattern, exception.FromError(validateErr).Context())
        }
    }
}

func TestValidatePattern_RefusesTheSelectNestedPastTheLevelsTranslateRenders(t *testing.T) {
    nested := func(levels int) string {
        return strings.Repeat("{g, select, other {", levels) + "{g}" + strings.Repeat("}}", levels)
    }

    deepPlural := strings.Repeat("{n, plural, other {", maxInterpolationDepth+1) + "#" + strings.Repeat("}}", maxInterpolationDepth+1)
    if validateErr := ValidatePattern(deepPlural); nil == validateErr || patternDefectNestedTooDeep != exception.FromError(validateErr).Context()["reason"] {
        t.Fatalf("expected %d nested plurals refused for their depth, got %v", maxInterpolationDepth+1, validateErr)
    }

    if rendered := formatMessage(nested(maxInterpolationDepth), map[string]any{"g": "a"}, "en"); "a" != rendered {
        t.Fatalf("expected %d nested selects rendered whole, got %q", maxInterpolationDepth, rendered)
    }

    if validateErr := ValidatePattern(nested(maxInterpolationDepth)); nil != validateErr {
        t.Fatalf("expected %d nested selects admitted, got %v", maxInterpolationDepth, exception.FromError(validateErr).Context())
    }

    if rendered := formatMessage(nested(maxInterpolationDepth+1), map[string]any{"g": "a"}, "en"); "{g}" != rendered {
        t.Fatalf("expected the renderer to write the block past %d levels as raw text, got %q", maxInterpolationDepth, rendered)
    }

    validateErr := ValidatePattern(nested(maxInterpolationDepth + 1))
    if nil == validateErr {
        t.Fatalf("expected %d nested selects refused", maxInterpolationDepth+1)
    }

    context := exception.FromError(validateErr).Context()
    expectedOffset := maxInterpolationDepth * len([]rune("{g, select, other {"))
    if expectedOffset != context["offset"] || patternDefectNestedTooDeep != context["reason"] {
        t.Fatalf("expected offset %d reason %q, got %v", expectedOffset, patternDefectNestedTooDeep, context)
    }
}

func TestTranslate_ACustomCatalogsMalformedPatternIsAnError(t *testing.T) {
    manager := NewManager(ManagerConfig{Catalogs: []translationcontract.Catalog{unvalidatedCatalog{locale: "en", message: "{g, select, male {he} female other {they}}"}}, FallbackLocales: []string{"en"}})

    for _, gender := range []string{"male", "female"} {
        rendered, translateErr := manager.Translate("pronoun", translationcontract.TranslateOptions{Parameters: map[string]any{"g": gender}, Locale: "en"})
        if "" != rendered || nil == translateErr {
            t.Fatalf("expected an empty message and an error for %q, got %q, %v", gender, rendered, translateErr)
        }

        context := exception.FromError(translateErr).Context()
        if "pronoun" != context["messageId"] || "en" != context["locale"] || DefaultDomain != context["domain"] || nil == context["offset"] || nil == context["reason"] {
            t.Fatalf("expected the error to name the message, the locale, the domain, the offset and the reason, got %v", context)
        }
    }
}

func TestValidatePattern_AgreesWithTheRenderersParseOfTheStyle(t *testing.T) {
    tokens := []string{"male", "other", "{x}", " ", "{y {z}}", "one", "{}", "\n"}
    random := rand.New(rand.NewSource(7))
    admitted := 0

    for attempt := 0; attempt < 20000; attempt++ {
        var style strings.Builder
        for count := 1 + random.Intn(8); 0 < count; count-- {
            style.WriteString(tokens[random.Intn(len(tokens))])
        }

        pattern := "{g, select," + style.String() + "}"
        if nil != ValidatePattern(pattern) {
            continue
        }

        admitted++

        selectors := parseSelectors([]rune(style.String()))
        otherBlock, hasOther := selectors["other"]
        if false == hasOther {
            t.Fatalf("admitted %q, but the renderer's parse holds no other block", pattern)
        }

        expected := formatMessage(string(otherBlock), nil, "en")
        if rendered := formatMessage(pattern, map[string]any{"g": "unmatched"}, "en"); expected != rendered {
            t.Fatalf("admitted %q, but an unmatched value rendered %q, not the other block %q", pattern, rendered, expected)
        }
    }

    if 0 == admitted {
        t.Fatalf("expected the generator to produce admitted patterns")
    }
}

func TestInterpolate_AQuotedPoundInAPluralBranchIsALiteralPound(t *testing.T) {
    pattern := "{n, plural, other {Order '#'{id}, # items, it''s ''#'' ok}}"

    result := formatMessage(pattern, map[string]any{"n": 5, "id": "A1"}, "en")
    if "Order #A1, 5 items, it's '5' ok" != result {
        t.Fatalf("expected '#' a literal # and '' an apostrophe in the plural branch, got %q", result)
    }
}

func TestInterpolate_AnApostropheOutsideAPluralBranchIsText(t *testing.T) {
    result := formatMessage("it''s '#' {name}", map[string]any{"name": "x"}, "en")
    if "it''s '#' x" != result {
        t.Fatalf("expected no quoting outside a plural branch, got %q", result)
    }
}

func TestInterpolate_AQuotedPoundInASelectInsideAPluralIsALiteralPound(t *testing.T) {
    pattern := "{n, plural, other {{kind, select, other {'#'#}}}}"

    result := formatMessage(pattern, map[string]any{"n": 3, "kind": "x"}, "en")
    if "#3" != result {
        t.Fatalf("expected the quote read in a select nested in a plural, got %q", result)
    }
}

func TestValidatePattern_RefusesAnUnclosedQuotedPoundInAPluralBlock(t *testing.T) {
    if nestedErr := ValidatePattern("{n, plural, other {{k, select, other {'#}}}}"); nil == nestedErr {
        t.Fatal("expected an unclosed quoted # refused in a select nested in a plural")
    }

    err := ValidatePattern("{n, plural, other {Order '#{id}}}")
    if nil == err {
        t.Fatal("expected an unclosed quoted # refused")
    }

    exceptionError, isExceptionError := err.(*exception.Error)
    if false == isExceptionError || patternDefectUnclosedQuote != exceptionError.Context()["reason"] || 25 != exceptionError.Context()["offset"] {
        t.Fatalf("expected the unclosed quote named at offset 25, got %v", err)
    }
}

func TestValidatePattern_AdmitsTheQuotesAndAnApostropheOutsideAPlural(t *testing.T) {
    for _, pattern := range []string{
        "{n, plural, other {Order '#'{id} it''s}}",
        "it's '#",
        "{g, select, other {it's '#}}",
    } {
        if err := ValidatePattern(pattern); nil != err {
            t.Fatalf("expected %q admitted, got %v", pattern, err)
        }
    }
}

func TestInterpolate_TheQuoteEdgeCases(t *testing.T) {
    for pattern, expected := range map[string]string{
        "{n, plural, other {''" + "'#'}}":                "'#",
        "{n, plural, other {{m, plural, other {'#'#}}}}": "#2",
        "{g, select, other {{n, plural, other {'#'#}}}}": "#5",
        "{n, plural, other {it's #}}":                    "it's 5",
    } {
        if result := formatMessage(pattern, map[string]any{"n": 5, "m": 2, "g": "x"}, "en"); expected != result {
            t.Fatalf("expected %q for %q, got %q", expected, pattern, result)
        }
    }

    if result := formatMessage("{n, plural, other {'#'#}}", map[string]any{"n": "x"}, "en"); "#x" != result {
        t.Fatalf("expected the quoted # kept beside the # a non-numeric plural writes as its value, got %q", result)
    }
}

func TestValidatePattern_NamesTheOffsetOfANestedQuote(t *testing.T) {
    err := ValidatePattern("{n, plural, other {{k, select, other {x'#}}}}")
    exceptionError, isExceptionError := err.(*exception.Error)
    if false == isExceptionError || 39 != exceptionError.Context()["offset"] {
        t.Fatalf("expected the nested quote named at offset 39, got %v", err)
    }
}

func TestFormatMessage_APluralOverAValueThatIsNoNumberWritesItsTextForThePound(t *testing.T) {
    formatted := formatMessage("{count, plural, one {# item} other {# items}}", map[string]any{"count": "many"}, "en")
    if "many items" != formatted {
        t.Fatalf("expected the value's text in place of the pound, got %q", formatted)
    }
}

func TestEvaluatePlural_AStringOutsideTheDecimalGrammarSelectsOtherAndPrintsItsText(t *testing.T) {
    pattern := "{count, plural, one {# message} other {# messages}}"

    for value, expected := range map[string]string{
        "Inf":      "Inf messages",
        "nan":      "nan messages",
        "infinity": "infinity messages",
        "0x1":      "0x1 messages",
        "1e0":      "1e0 messages",
        "1":        "1 message",
        "5":        "5 messages",
    } {
        if result := formatMessage(pattern, map[string]any{"count": value}, "en"); expected != result {
            t.Fatalf("count=%q: expected %q, got %q", value, expected, result)
        }
    }
}

func TestEvaluatePlural_AJsonNumberReadsAsTheStringOfItsDigits(t *testing.T) {
    pattern := "{count, plural, =1 {exactly one} one {# item} other {# items}}"

    for _, text := range []string{"1.0", "1e3", "0x10", "2.50", "9007199254740993"} {
        expected := formatMessage(pattern, map[string]any{"count": text}, "en")

        if result := formatMessage(pattern, map[string]any{"count": json.Number(text)}, "en"); expected != result {
            t.Fatalf("json.Number(%q): expected %q as the string door renders it, got %q", text, expected, result)
        }
    }
}

func TestValidatePattern_RefusesAPluralKeywordNoNumberCanSelect(t *testing.T) {
    for _, testCase := range []struct {
        pattern string
        offset  int
    }{
        {"{n, plural, on {a} other {b}}", 12},
        {"{n, plural, =x {a} other {b}}", 12},
        {"{n, plural, one {a} =1.0 {b} other {c}}", 20},
        {"{n, plural, other {{m, plural, =01 {a} other {b}}}}", 31},
    } {
        validateErr := ValidatePattern(testCase.pattern)
        if nil == validateErr {
            t.Fatalf("expected %q refused", testCase.pattern)
        }

        context := exception.FromError(validateErr).Context()
        if testCase.offset != context["offset"] || patternDefectUnknownPluralKeyword != context["reason"] {
            t.Fatalf("%q: expected offset %d reason %q, got %v", testCase.pattern, testCase.offset, patternDefectUnknownPluralKeyword, context)
        }
    }

    for _, pattern := range []string{
        "{n, plural, zero {a} one {b} two {c} few {d} many {e} other {f}}",
        "{n, plural, =0 {a} =1 {b} =-1 {c} =2.5 {d} =9007199254740993 {e} other {f}}",
        "{g, select, on {a} =x {b} other {c}}",
    } {
        if validateErr := ValidatePattern(pattern); nil != validateErr {
            t.Fatalf("expected %q admitted, got %v", pattern, exception.FromError(validateErr).Context())
        }
    }
}

type namedQuantity int

type namedText string

type selfPointer *selfPointer

type writtenQuantity int

func (instance writtenQuantity) String() string {
    return "a few"
}

func TestFormatMessage_ReadsAPointerAndANamedKindAsTheirValue(t *testing.T) {
    name := "Ana"
    named := namedQuantity(1)
    pointer := &named
    ratio := float32(0.1)
    moment := time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC)
    number := json.Number("1")
    var boxed any = named
    var cycle selfPointer
    cycle = &cycle

    const plural = "{value, plural, one {# item} other {# items}}"

    for label, testCase := range map[string]struct {
        pattern  string
        value    any
        expected string
    }{
        "pointer":                      {"{value}", &name, "Ana"},
        "nil pointer":                  {"{value}", (*string)(nil), ""},
        "nil pointer in a plural":      {plural, (*int)(nil), " items"},
        "nil pointer with a String":    {"{value}", (*time.Time)(nil), ""},
        "pointer with a String":        {"{value}", &moment, moment.String()},
        "named number":                 {plural, named, "1 item"},
        "pointer to a pointer":         {plural, &pointer, "1 item"},
        "named text in a select":       {"{value, select, vip {gold} other {none}}", namedText("vip"), "gold"},
        "number that writes itself":    {plural, writtenQuantity(1), "a few items"},
        "json number":                  {plural, json.Number("1"), "1 item"},
        "pointer to a json number":     {plural, &number, "1 item"},
        "pointer to an interface":      {plural, &boxed, "1 item"},
        "float32 keeps its short form": {"{value}", &ratio, "0.1"},
        "untyped nil":                  {"{value}", nil, ""},
    } {
        if rendered := formatMessage(testCase.pattern, map[string]any{"value": testCase.value}, "en"); testCase.expected != rendered {
            t.Errorf("%s: expected %q, got %q", label, testCase.expected, rendered)
        }
    }

    /* it only has to return */
    _ = formatMessage("{value}", map[string]any{"value": cycle}, "en")
}
