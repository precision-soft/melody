package internal

import (
    "strings"
    "testing"
    "time"
)

func TestRedactQueryValuesForDiagnostics_KeepsNamesAndRedactsValues(t *testing.T) {
    redacted := RedactQueryValuesForDiagnostics("apiKey=live-credential&page=2")

    if true == strings.Contains(redacted, "live-credential") {
        t.Fatalf("the credential survived redaction: %q", redacted)
    }

    for _, parameterName := range []string{"apiKey", "page"} {
        if false == strings.Contains(redacted, parameterName) {
            t.Fatalf("expected the parameter name %q to survive, got %q", parameterName, redacted)
        }
    }
}

func TestRedactQueryValuesForDiagnostics_RedactsAnUnparseableQueryWhole(t *testing.T) {
    redacted := RedactQueryValuesForDiagnostics("%zz=secret-value")

    if true == strings.Contains(redacted, "secret-value") {
        t.Fatalf("an unparseable query leaked its values: %q", redacted)
    }

    if RedactedQueryValue != redacted {
        t.Fatalf("expected an unparseable query to be redacted whole, got %q", redacted)
    }
}

func TestRedactQueryValuesForDiagnostics_LeavesAnEmptyQueryEmpty(t *testing.T) {
    if "" != RedactQueryValuesForDiagnostics("") {
        t.Fatalf("expected an absent query to stay absent rather than become a redaction marker")
    }
}

func TestRedactQueryValuesForDiagnostics_KeepsOrderAndMultiplicity(t *testing.T) {
    cases := []struct {
        signed  string
        request string
    }{
        {"b=2&a=1", "a=1&b=2"},
        {"a=1", "a=1&a=2"},
        {"a=1&a=2&a=3", "a=9"},
    }

    for _, testCase := range cases {
        signed := RedactQueryValuesForDiagnostics(testCase.signed)
        request := RedactQueryValuesForDiagnostics(testCase.request)

        if signed == request {
            t.Fatalf("expected %q and %q to render differently, both rendered %q", testCase.signed, testCase.request, signed)
        }

        for _, rendered := range []string{signed, request} {
            if true == strings.Contains(rendered, "1") || true == strings.Contains(rendered, "2") || true == strings.Contains(rendered, "9") {
                t.Fatalf("a value survived the redaction: %q", rendered)
            }
        }
    }

    if "b=xxxxx&a=xxxxx" != RedactQueryValuesForDiagnostics("b=2&a=1") {
        t.Fatalf("expected the names in their written order, got %q", RedactQueryValuesForDiagnostics("b=2&a=1"))
    }

    if "a=xxxxx&a=xxxxx" != RedactQueryValuesForDiagnostics("a=1&a=2") {
        t.Fatalf("expected every occurrence of a repeated name kept, got %q", RedactQueryValuesForDiagnostics("a=1&a=2"))
    }

    if "xxxxx&a=xxxxx" != RedactQueryValuesForDiagnostics("9f8a7b3c&a=1") {
        t.Fatalf("expected a pair with no equals redacted whole, got %q", RedactQueryValuesForDiagnostics("9f8a7b3c&a=1"))
    }

    if "a=xxxxx" != RedactQueryValuesForDiagnostics("a=1;b=2") {
        t.Fatalf("expected the semicolon-joined tail redacted as the value it is, got %q", RedactQueryValuesForDiagnostics("a=1;b=2"))
    }
}

func TestRedactQueryValuesForDiagnostics_LeavesAnEmptySegmentEmpty(t *testing.T) {
    if "a=xxxxx&" != RedactQueryValuesForDiagnostics("a=1&") {
        t.Fatalf("expected the trailing empty segment to stay empty, got %q", RedactQueryValuesForDiagnostics("a=1&"))
    }

    if "a=xxxxx&&b=xxxxx" != RedactQueryValuesForDiagnostics("a=1&&b=2") {
        t.Fatalf("expected the doubled separator to stay as written, got %q", RedactQueryValuesForDiagnostics("a=1&&b=2"))
    }

    if "xxxxx&" != RedactQueryValuesForDiagnostics("9f8a7b3c&") {
        t.Fatalf("expected the bare token to become the marker and the empty segment to stay empty, got %q", RedactQueryValuesForDiagnostics("9f8a7b3c&"))
    }
}

func TestRedactRefererForDiagnostics_RedactsTheQueryAndDropsTheFragmentAndTheUserInformation(t *testing.T) {
    for referer, expected := range map[string]string{
        "":                                       "",
        "https://example.com/from":               "https://example.com/from",
        "https://example.com/reset?token=s3cr3t": "https://example.com/reset?token=xxxxx",
        "https://example.com/a?x=1&token=s3cr3t#f":  "https://example.com/a?x=xxxxx&token=xxxxx",
        "https://example.com/callback#token=s3cr3t": "https://example.com/callback",
        "https://user:pass@example.com/from?k=v":    "https://example.com/from?k=xxxxx",
        "https://example.com/%zz?token=s3cr3t":      "https://example.com/%zz",
        "https://example.com/%zz#token=s3cr3t":      "https://example.com/%zz",
    } {
        if actual := RedactRefererForDiagnostics(referer); expected != actual {
            t.Fatalf("expected the referer %q to be journaled as %q, got %q", referer, expected, actual)
        }
    }
}

func TestRedactRefererForDiagnostics_AnUnparsableRefererDropsItsUserInformation(t *testing.T) {
    for referer, expected := range map[string]string{
        "https://user:s3cr3t@example.com/%zz?token=s3cr3t": "https://example.com/%zz",
        "https://user:s3cr3t@example.com/%zz":              "https://example.com/%zz",
        "//user:s3cr3t@example.com/%zz#f":                  "//example.com/%zz",
    } {
        if actual := RedactRefererForDiagnostics(referer); expected != actual {
            t.Fatalf("expected the referer %q to be journaled as %q, got %q", referer, expected, actual)
        }
    }
}

func TestRedactUrlUserInfoForDiagnostics_DropsTheUserInformationParsedOrNot(t *testing.T) {
    for value, expected := range map[string]string{
        "":                                    "",
        "https://example.com/app":             "https://example.com/app",
        "https://user:s3cr3t@example.com/app": "https://example.com/app",
        "https://user:s3cr3t@example.com?a=1": "https://example.com?a=1",
        "https://user:s3cr3t@example.com/%zz": "https://example.com/%zz",
        "https://us@er:s3cr3t@example.com":    "https://example.com",
        "user:s3cr3t@example.com":             "example.com",
        "https://example.com/path@segment":    "https://example.com/path@segment",
        "//user:s3cr3t@example.com/app":       "//example.com/app",
    } {
        if actual := RedactUrlUserInfoForDiagnostics(value); expected != actual {
            t.Fatalf("expected %q to be written as %q, got %q", value, expected, actual)
        }
    }
}

func TestRedactUrlUserInfoForDiagnostics_APasswordHoldingARawDelimiterIsNeverQuoted(t *testing.T) {
    for _, password := range []string{"s3/cr3t", "s3?cr3t", "s3#cr3t"} {
        value := "https://user:" + password + "@example.com/app"

        if actual := RedactUrlUserInfoForDiagnostics(value); "https://example.com/app" != actual {
            t.Fatalf("expected %q to be written as %q, got %q", value, "https://example.com/app", actual)
        }

        if actual := RedactRefererForDiagnostics(value + "?token=t0ken"); "https://example.com/app" != actual {
            t.Fatalf("expected the referer %q to be journaled as %q, got %q", value+"?token=t0ken", "https://example.com/app", actual)
        }
    }
}

func TestRedactUrlUserInfoInText_RedactsTheUserInformationOfEveryUrlAndDsnInAText(t *testing.T) {
    for text, expected := range map[string]string{
        "dial postgres://app:s3cret@db:5432/app failed":            "dial postgres://xxxxx@db:5432/app failed",
        "open app:s3cret@tcp(db:3306)/app?parseTime=true: refused": "open xxxxx@tcp(db:3306)/app?parseTime=true: refused",
        `dsn "root:p@ss@unix(/run/mysqld.sock)/app"`:               `dsn "xxxxx@unix(/run/mysqld.sock)/app"`,
        "two: amqp://a:b@one/ and redis://:token@two:6379/0":       "two: amqp://xxxxx@one/ and redis://xxxxx@two:6379/0",
        "postgres://app:p@ss@db/app":                               "postgres://xxxxx@db/app",
        "https://example.com/path?mail=a@b.c stays":                "https://example.com/path?mail=a@b.c stays",
        "a user@example.com address and a 10:30 time stay":         "a user@example.com address and a 10:30 time stay",
    } {
        if redacted := RedactUrlUserInfoInText(text); expected != redacted {
            t.Fatalf("%q: expected %q, got %q", text, expected, redacted)
        }
    }
}

func TestRedactUrlUserInfoInText_RedactsARawDelimiterPasswordTheShortDsnFormsAndAPasswordPair(t *testing.T) {
    for text, expected := range map[string]string{
        `parse "postgres://app:s3/cr3t@db/app": invalid port`: `parse "postgres://xxxxx@db/app": invalid port`,
        "dial postgres://app:s3?cr3t@db/app failed":           "dial postgres://xxxxx@db/app failed",
        "dial amqp://app:s3#cr3t@rabbit/ failed":              "dial amqp://xxxxx@rabbit/ failed",
        "open root:s3cret@/app: refused":                      "open xxxxx@/app: refused",
        "open root:s3cret@(db:3306)/app: refused":             "open xxxxx@(db:3306)/app: refused",
        "connect host=db user=app password=s3cret dbname=app": "connect host=db user=app password=xxxxx dbname=app",
        "connect host=db Password = 's3 cr3t' dbname=app":     "connect host=db Password = xxxxx dbname=app",
        "open mysql://root:s3cret@/app: refused":              "open mysql://xxxxx@/app: refused",
        "https://example.com:8443/path?mail=a@b.c stays":      "https://example.com:8443/path?mail=a@b.c stays",
    } {
        if redacted := RedactUrlUserInfoInText(text); expected != redacted {
            t.Fatalf("%q: expected %q, got %q", text, expected, redacted)
        }
    }
}

func TestRedactUrlUserInfoInText_APasswordHoldingAQuoteASpaceOrAnAngleBracketOrUserDigitsIsRedactedWhole(t *testing.T) {
    for text, expected := range map[string]string{
        `parse "postgres://app:s3\"cr3t@db/app": invalid port`:           `parse "postgres://xxxxx@db/app": invalid port`,
        "dial postgres://app:s3 cr3t@db/app failed":                      "dial postgres://xxxxx@db/app failed",
        "dial postgres://app:s3'cr3t@db/app failed":                      "dial postgres://xxxxx@db/app failed",
        "dial postgres://app:s3<cr>3t@db/app failed":                     "dial postgres://xxxxx@db/app failed",
        "dial postgres://app:s3 c@r3t@db/app failed":                     "dial postgres://xxxxx@db/app failed",
        "dial postgres://app:2024/x@db/app failed":                       "dial postgres://xxxxx@db/app failed",
        `parse "postgres://app:50%off@db/app": invalid URL escape "%of"`: `parse "postgres://xxxxx@db/app": invalid URL escape "%of"`,
        "dial postgres://db:5432/app failed for user@example.com":        "dial postgres://db:5432/app failed for user@example.com",
        "see https://registry.example.com/@scope/package":                "see https://registry.example.com/@scope/package",
        "dial postgres://db:5432 failed\nmail user@example.com":          "dial postgres://db:5432 failed\nmail user@example.com",
        "dial postgres://db:5432 failed for user@example.com":            "dial postgres://db:5432 failed for user@example.com",
        "dial=postgres://db:5432 user=app mail=user@example.com":         "dial=postgres://db:5432 user=app mail=user@example.com",
        "dial postgres://app:1234 5@db/app failed":                       "dial postgres://xxxxx@db/app failed",
    } {
        if redacted := RedactUrlUserInfoInText(text); expected != redacted {
            t.Fatalf("%q: expected %q, got %q", text, expected, redacted)
        }
    }
}

func TestRedactUrlUserInfoInText_APasswordPairUnderAnyKeyNamingAPasswordIsRedactedThroughItsEscapes(t *testing.T) {
    for text, expected := range map[string]string{
        "connect host=db sslpassword=s3cret dbname=app":     "connect host=db sslpassword=xxxxx dbname=app",
        "env PGPASSWORD=s3cret psql":                        "env PGPASSWORD=xxxxx psql",
        "env DB_PASSWORD=s3cret":                            "env DB_PASSWORD=xxxxx",
        "user_password=s3cret&next=1":                       "user_password=xxxxx&next=1",
        "DB_PASSWORD_FILE=/run/secrets/db":                  "DB_PASSWORD_FILE=xxxxx",
        `connect host=db password='ab\'cd' dbname=app`:      "connect host=db password=xxxxx dbname=app",
        `connect host=db password="ab\"cd ef" dbname=app`:   "connect host=db password=xxxxx dbname=app",
        "connect host=db password='never closed dbname=app": "connect host=db password=xxxxx",
        `connect host=db password='ends on a backslash\`:    "connect host=db password=xxxxx",
        "a passwordless sign-in stays":                      "a passwordless sign-in stays",
        `connect host=db password=ab"cd dbname=app`:         "connect host=db password=xxxxx dbname=app",
        `connect host=db password=ab'cd dbname=app`:         "connect host=db password=xxxxx dbname=app",
    } {
        if redacted := RedactUrlUserInfoInText(text); expected != redacted {
            t.Fatalf("%q: expected %q, got %q", text, expected, redacted)
        }
    }
}

func TestRedactUrlUserInfoInText_ADigitsPasswordHoldingARawQueryOrFragmentDelimiterIsRedacted(t *testing.T) {
    for text, expected := range map[string]string{
        "dial postgres://user:12?3@host/db failed": "dial postgres://xxxxx@host/db failed",
        "dial postgres://user:12#3@host/db failed": "dial postgres://xxxxx@host/db failed",
        "dial postgres://user:12?3@host failed":    "dial postgres://xxxxx@host failed",
    } {
        if redacted := RedactUrlUserInfoInText(text); expected != redacted {
            t.Fatalf("%q: expected %q, got %q", text, expected, redacted)
        }
    }
}

func TestRedactUrlUserInfoInText_APasswordHoldingASlashAndAnotherDelimiterOrAnAtAndASlashIsRedactedWhole(t *testing.T) {
    for text, expected := range map[string]string{
        "dial postgres://app:p/a b@db:5432/app failed":   "dial postgres://xxxxx@db:5432/app failed",
        `dial "postgres://app:p/a"b@db:5432/app" failed`: `dial "postgres://xxxxx@db:5432/app" failed`,
        "dial postgres://app:p/a<b@db/app failed":        "dial postgres://xxxxx@db/app failed",
        "dial postgres://app:p@ss/w@db/app failed":       "dial postgres://xxxxx@db/app failed",
        "dial postgres://db:5432/app b@c failed":         "dial postgres://db:5432/app b@c failed",
        "see https://registry.example.com/@scope/pkg":    "see https://registry.example.com/@scope/pkg",
    } {
        if redacted := RedactUrlUserInfoInText(text); expected != redacted {
            t.Fatalf("%q: expected %q, got %q", text, expected, redacted)
        }
    }

    if redacted := RedactUrlUserInfoForDiagnostics("postgres://app:p@ss/w@db/app"); "postgres://db/app" != redacted {
        t.Fatalf("expected the password's tail redacted, got %q", redacted)
    }
}

func TestRedactUrlUserInfoInText_AGoSqlDsnPasswordHoldingASpaceIsRedacted(t *testing.T) {
    for text, expected := range map[string]string{
        "open app:pa ss@tcp(db:3306)/x failed":    "open xxxxx@tcp(db:3306)/x failed",
        "error: open app:pa ss wd@tcp(db:3306)/x": "error: open xxxxx@tcp(db:3306)/x",
        "dsn=app:pa\tss@/x":                       "dsn=xxxxx@/x",
        "open app:secret@tcp(db:3306)/x failed":   "open xxxxx@tcp(db:3306)/x failed",
        "mail admin@/x failed":                    "mail admin@/x failed",
        "time 10:30\nmail admin@/x":               "time 10:30\nmail admin@/x",
        "dial https://db:5432/app as x@/y":        "dial https://db:5432/app as x@/y",
        "open app:pw x //h:p@/db":                 "open xxxxx@/db",
        "open a:b then app:secret@tcp(db)/x":      "open a:b then xxxxx@tcp(db)/x",
        "a:b\nss@tcp(db)/x":                       "a:b\nss@tcp(db)/x",
    } {
        if redacted := RedactUrlUserInfoInText(text); expected != redacted {
            t.Fatalf("%q: expected %q, got %q", text, expected, redacted)
        }
    }
}

func TestRedactUrlUserInfoInText_ALongHostileLineIsRedactedInLinearTime(t *testing.T) {
    timed := func(name string, text string) time.Duration {
        redacted := ""
        elapsed := measuredCpuTime(
            func() {
                redacted = RedactUrlUserInfoInText(text)
            },
        )

        if "" == redacted {
            t.Fatalf("%s: expected the text answered", name)
        }

        return elapsed
    }

    for _, testCase := range []struct {
        name   string
        unit   string
        repeat int
        tail   string
    }{
        {"go sql driver addresses after short words", "a@/ ", 64 << 10, ""},
        {"go sql driver addresses in one word", "a@/", 85 << 10, ""},
        {"urls whose authority holds a colon", "a://b:c ", 128 << 10, "@"},
    } {
        quarterText := strings.Repeat(testCase.unit, testCase.repeat/4) + testCase.tail
        text := strings.Repeat(testCase.unit, testCase.repeat) + testCase.tail

        /* cpu time, best of three; 4x the text costs 4x linear, 16x quadratic */
        quarter := time.Hour
        for attempt := 0; attempt < 3; attempt = attempt + 1 {
            if elapsed := timed(testCase.name, quarterText); elapsed < quarter {
                quarter = elapsed
            }
        }

        whole := time.Hour
        for attempt := 0; attempt < 3 && 10*quarter < whole; attempt = attempt + 1 {
            if elapsed := timed(testCase.name, text); elapsed < whole {
                whole = elapsed
            }
        }

        if 10*quarter < whole {
            t.Fatalf("%s: expected %d bytes redacted in linear time, took %v against %v for a quarter of them", testCase.name, len(text), whole, quarter)
        }
    }
}

func TestRedactUrlUserInfoInText_ALongOrManyAddressedTextIsRedactedAsItsShortLines(t *testing.T) {
    padding := strings.Repeat("word ", 20000)
    goSqlWords := strings.Repeat("a@/ ", 1000)

    for name, testCase := range map[string]struct {
        text     string
        expected string
    }{
        "addresses far apart on one line": {
            text:     "open " + padding + "app:secret@tcp(db:3306)/x and " + padding + "redis://:token@two:6379/0 done",
            expected: "open " + padding + "xxxxx@tcp(db:3306)/x and " + padding + "redis://xxxxx@two:6379/0 done",
        },
        "one url per line": {
            text:     strings.Repeat("dial postgres://app:s3cret@db:5432/app failed\n", 2000),
            expected: strings.Repeat("dial postgres://xxxxx@db:5432/app failed\n", 2000),
        },
        "urls on one line": {
            text:     strings.Repeat("amqp://a:b@one/ ", 5000),
            expected: strings.Repeat("amqp://xxxxx@one/ ", 5000),
        },
        "a dsn after go sql driver words": {
            text:     goSqlWords + "app:secret@tcp(db)/x",
            expected: goSqlWords + "xxxxx@tcp(db)/x",
        },
        "a pair and a dsn repeated": {
            text:     strings.Repeat("open a:b then app:secret@tcp(db)/x ", 2000),
            expected: strings.Repeat("open a:b then xxxxx@tcp(db)/x ", 2000),
        },
        "a colon word before a line break, repeated": {
            text:     strings.Repeat("a:b\nss@tcp(db)/x\n", 2000),
            expected: strings.Repeat("a:b\nss@tcp(db)/x\n", 2000),
        },
        "a dsn opening each line after a word of the line before": {
            text:     strings.Repeat("dial\napp:secret@tcp(db)/x\n", 2000),
            expected: strings.Repeat("dial\nxxxxx@tcp(db)/x\n", 2000),
        },
        "a password holding a space before a long tail": {
            text:     "open app:pw x //h:p@/db " + padding,
            expected: "open xxxxx@/db " + padding,
        },
    } {
        if redacted := RedactUrlUserInfoInText(testCase.text); testCase.expected != redacted {
            t.Fatalf("%s: expected the long text redacted as its short form, got %d bytes against %d", name, len(redacted), len(testCase.expected))
        }
    }
}
