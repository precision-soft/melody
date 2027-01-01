package config

import (
    "testing/fstest"
    "context"
    "errors"
    "fmt"
    "io/fs"
    "os"
    "path/filepath"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestPreprocessDotEnvContent_KeepsMultilineQuotedValues(t *testing.T) {
    content := "KEY=\"first\n# not a comment\n\nlast\"\nOTHER=plain # trailing comment\n"

    processed, err := preprocessDotEnvContent(content, DefaultEnvironmentSourceMaxLineBytes)
    if nil != err {
        t.Fatalf("preprocess: %v", err)
    }

    if false == strings.Contains(processed, "# not a comment") {
        t.Fatalf("a '#' inside a quoted value is data, not a comment: %q", processed)
    }
    if false == strings.Contains(processed, "last\"") {
        t.Fatalf("the quoted value lost its tail: %q", processed)
    }

    source := writeDotEnvFiles(t, map[string]string{
        ".env": "OTHER=plain # trailing comment\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }
    if "plain" != values["OTHER"] {
        t.Fatalf("expected godotenv's countback to strip the real trailing comment, got %q", values["OTHER"])
    }
}

func TestPreprocessDotEnvContent_StripsTheByteOrderMark(t *testing.T) {
    processed, err := preprocessDotEnvContent("\ufeffMELODY_ENV=prod\nFOO=bar\n", DefaultEnvironmentSourceMaxLineBytes)
    if nil != err {
        t.Fatalf("preprocess: %v", err)
    }

    if true == strings.ContainsRune(processed, '\ufeff') {
        t.Fatalf("the byte order mark survived preprocessing: %q", processed)
    }
    if false == strings.HasPrefix(processed, "MELODY_ENV=prod") {
        t.Fatalf("expected the first assignment to be parseable, got %q", processed)
    }
}

func TestPreprocessDotEnvContent_KeepsBackslashEscapedQuotesInsideValues(t *testing.T) {
    content := `CONFIG="prefix \"section # note\" suffix"` + "\n"

    processed, err := preprocessDotEnvContent(content, DefaultEnvironmentSourceMaxLineBytes)
    if nil != err {
        t.Fatalf("preprocess: %v", err)
    }

    expected := `CONFIG="prefix \` + escapedDoubleQuoteMarker + `section # note\` + escapedDoubleQuoteMarker + ` suffix"`
    if expected != processed {
        t.Fatalf("an escaped quote must not terminate the value, so the '#' inside it is data: expected %q, got %q", expected, processed)
    }
}

func TestPreprocessDotEnvContent_LiteralQuoteInUnquotedValueDoesNotSpanLines(t *testing.T) {
    content := "NOTE=say \"hello\nB=\"line1\n# data line\nline2\"\n"

    processed, err := preprocessDotEnvContent(content, DefaultEnvironmentSourceMaxLineBytes)
    if nil != err {
        t.Fatalf("preprocess: %v", err)
    }

    if false == strings.Contains(processed, "# data line") {
        t.Fatalf("a stray quote in NOTE must not flip cross-line state and drop B's interior line: %q", processed)
    }
    if false == strings.Contains(processed, "NOTE=say \"hello") {
        t.Fatalf("the unquoted NOTE value with a literal quote must be preserved: %q", processed)
    }
}

func TestLoadExistingDotEnvFile_PreservesQuotedWhitespace(t *testing.T) {
    directory := t.TempDir()

    writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte("PADDED=\"  spaced  \"\n"), 0o600)
    if nil != writeErr {
        t.Fatalf("write env file: %s", writeErr.Error())
    }

    source := NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{})
    values := make(map[string]string)

    if loadErr := source.loadExistingDotEnvFile(values, ".env"); nil != loadErr {
        t.Fatalf("load env file: %s", loadErr.Error())
    }

    if "  spaced  " != values["PADDED"] {
        t.Fatalf("expected quoted whitespace preserved, got %q", values["PADDED"])
    }
}

func TestLoadExistingDotEnvFile_RefusesASeparatorlessLastLine(t *testing.T) {
    for _, content := range []string{"FIRST=1\nMELODY_ENV", "FIRST=1\nMELODY_ENV\n"} {
        directory := t.TempDir()

        writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte(content), 0o600)
        if nil != writeErr {
            t.Fatalf("write env file: %s", writeErr.Error())
        }

        source := NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{})
        values := make(map[string]string)

        if loadErr := source.loadExistingDotEnvFile(values, ".env"); nil == loadErr {
            t.Fatalf("%q: expected the separatorless last line refused, got values %v", content, values)
        }
    }
}

func TestPreprocessDotEnvContent_InlineHashWithoutLeadingSpaceIsKept(t *testing.T) {
    processed, err := preprocessDotEnvContent("COLOR=#ffffff\nPASSWORD=ab#cd", DefaultEnvironmentSourceMaxLineBytes)
    if nil != err {
        t.Fatalf("unexpected error: %s", err.Error())
    }

    expected := "COLOR=#ffffff\nPASSWORD=ab#cd"
    if expected != processed {
        t.Fatalf("expected %q, got %q", expected, processed)
    }
}

func TestPreprocessDotEnvContent_WhitespacePrecededHashIsComment(t *testing.T) {
    processed, err := preprocessDotEnvContent("KEY=value # trailing comment\n# full line comment\nOTHER=1", DefaultEnvironmentSourceMaxLineBytes)
    if nil != err {
        t.Fatalf("unexpected error: %s", err.Error())
    }

    expected := "KEY=value # trailing comment\nOTHER=1"
    if expected != processed {
        t.Fatalf("expected %q, got %q", expected, processed)
    }

    source := writeDotEnvFiles(t, map[string]string{
        ".env": "KEY=value # trailing comment\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }
    if "value" != values["KEY"] {
        t.Fatalf("expected godotenv's own countback to cut the trailing comment, got %q", values["KEY"])
    }
}

func TestLoad_EmptyValueFollowedByAComment_ReadsEmpty(t *testing.T) {
    cases := []struct {
        line     string
        expected string
    }{
        {"APP_SECRET= # fill this in", ""},
        {"APP_SECRET=   # set to something", ""},
        {"APP_SECRET=\t# tab before the hash", ""},
        {"APP_SECRET=real # trailing comment", "real"},
        {"APP_SECRET=", ""},
    }

    for _, oneCase := range cases {
        source := writeDotEnvFiles(t, map[string]string{
            ".env": oneCase.line + "\n",
        })

        values, loadErr := source.Load(context.Background())
        if nil != loadErr {
            t.Fatalf("%q: load error: %v", oneCase.line, loadErr)
        }
        if oneCase.expected != values["APP_SECRET"] {
            t.Fatalf("%q: expected %q, got %q", oneCase.line, oneCase.expected, values["APP_SECRET"])
        }
    }
}

func TestLoad_DollarInsideTheCommentOfAnEmptyValueIsNotAReference(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "APP_SECRET=   # set to $SECRET_VALUE\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("expected the comment to be cut before its dollar is read as a reference, got: %v", loadErr)
    }
    if "" != values["APP_SECRET"] {
        t.Fatalf("expected the empty value, got %q", values["APP_SECRET"])
    }
}

func TestPreprocessDotEnvContent_HashGluedToTheSeparatorIsData(t *testing.T) {
    processed, err := preprocessDotEnvContent("KEY=#glued\n", DefaultEnvironmentSourceMaxLineBytes)
    if nil != err {
        t.Fatalf("unexpected error: %s", err.Error())
    }
    if "KEY=#glued" != processed {
        t.Fatalf("expected the glued hash kept as data, got %q", processed)
    }

    source := writeDotEnvFiles(t, map[string]string{
        ".env": "KEY=#glued\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }
    if "#glued" != values["KEY"] {
        t.Fatalf("expected %q, got %q", "#glued", values["KEY"])
    }
}

func TestLoad_UnterminatedQuotedValueContainingNearCarriesNoFileContent(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "PASSWORD=\"hunter2 near the door\n",
    })

    _, loadErr := source.Load(context.Background())
    if nil == loadErr {
        t.Fatalf("expected the unterminated quoted value to fail the parse")
    }

    renderedLogContext := fmt.Sprintf("%v", exception.LogContext(loadErr, exception.LogContextOptions{}))
    if false == strings.Contains(renderedLogContext, "parseFailure:unterminated quoted value") {
        t.Fatalf("expected the failure reported by its shape, got: %s", renderedLogContext)
    }
    if true == strings.Contains(renderedLogContext, "hunter2") {
        t.Fatalf("expected the credential to stay out of the rendered log context: %s", renderedLogContext)
    }
}

func TestLoad_CommentCutMatchesGodotenv(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "GREETING=hello # world # x\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }
    if "hello # world" != values["GREETING"] {
        t.Fatalf("expected the godotenv reading of the doubled hash, got %q", values["GREETING"])
    }
}

func TestLoad_PreservesNonUtf8BytesInQuotedValues(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "DB_PASSWORD='caf\xe9'\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }
    if "caf\xe9" != values["DB_PASSWORD"] {
        t.Fatalf("expected the Latin-1 byte preserved exactly, got %q", values["DB_PASSWORD"])
    }
}

func TestLoad_RefusesAnUnquotedValueThatIsNotUtf8(t *testing.T) {
    for _, testCase := range []struct {
        file    string
        content string
        key     string
    }{
        {".env", "DB_PASSWORD=caf\xe9\n", "DB_PASSWORD"},
        {".env", "export DB_PASSWORD = caf\xe9 # note\n", "DB_PASSWORD"},
        {".env", "DB_PASSWORD: caf\xe9\n", "DB_PASSWORD"},
        {".env", "APP_NAME=\"shop\" DB_PASSWORD=caf\xe9\n", "DB_PASSWORD"},
        {".env", "APP_NAME='shop' DB_PASSWORD=caf\xe9\n", "DB_PASSWORD"},
        {".env", "APP_NAME=\"a\nb\" DB_PASSWORD=caf\xe9\n", "DB_PASSWORD"},
        {".env", "DB_PASSWORD=abc #caf\xe9 # note\n", "DB_PASSWORD"},
        {".env.local", "DB_PASSWORD=caf\xe9\n", "DB_PASSWORD"},
        {".env.dev", "DB_PASSWORD=caf\xe9\n", "DB_PASSWORD"},
    } {
        files := map[string]string{".env": "MELODY_ENV=dev\n"}
        files[testCase.file] = files[testCase.file] + testCase.content

        _, loadErr := writeDotEnvFiles(t, files).Load(context.Background())

        refusal := findEnvironmentSourceError(loadErr, "an unquoted env value is not valid UTF-8")
        if nil == refusal || "["+testCase.key+"]" != fmt.Sprint(refusal.Context()["environmentKeys"]) {
            t.Fatalf("%q: expected the refusal naming %s, got %v", testCase.content, testCase.key, loadErr)
        }

        if false == strings.HasSuffix(fmt.Sprint(refusal.Context()["path"]), testCase.file) {
            t.Fatalf("%q: expected the file %s named, got %v", testCase.content, testCase.file, refusal.Context())
        }

        if true == strings.Contains(fmt.Sprintf("%v %v", loadErr, refusal.Context()), "caf") {
            t.Fatalf("%q: expected the value out of the refusal", testCase.content)
        }
    }
}

func TestLoad_AdmitsWhatGodotenvDoesNotRewrite(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "MELODY_ENV=dev\nAPP_NAME=shop # caf\xe9\n# caf\xe9\nDB_PASSWORD='caf\xe9' # caf\xe9\nAPP_MARK=\ufffd\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("expected the file admitted, got %v", loadErr)
    }

    if "shop" != values["APP_NAME"] || "caf\xe9" != values["DB_PASSWORD"] || "\ufffd" != values["APP_MARK"] {
        t.Fatalf("expected the values read as the file holds them, got %q", values)
    }
}

func findEnvironmentSourceError(err error, message string) *exception.Error {
    for nil != err {
        if typed, isTyped := err.(*exception.Error); true == isTyped && true == strings.HasPrefix(typed.Message(), message) {
            return typed
        }

        unwrapper, isUnwrapper := err.(interface{ Unwrap() error })
        if false == isUnwrapper {
            return nil
        }

        err = unwrapper.Unwrap()
    }

    return nil
}

func TestLoad_RefusesAnEnvironmentFileThatRenamesTheEnvironment(t *testing.T) {
    for _, file := range []string{".env.prod", ".env.prod.local"} {
        source := writeDotEnvFiles(t, map[string]string{
            ".env": "MELODY_ENV=prod\nDB_PASSWORD=hunter2\n",
            file:   "MELODY_ENV=dev\n",
        })

        _, loadErr := source.Load(context.Background())

        refusal := findEnvironmentSourceError(loadErr, "a per-environment env file renames the environment")
        if nil == refusal {
            t.Fatalf("%s: expected the rename refused, got %v", file, loadErr)
        }

        if "prod" != refusal.Context()["selectedEnvironment"] || "dev" != refusal.Context()["overwritingEnvironment"] || EnvironmentNameKey != refusal.Context()["environmentKey"] {
            t.Fatalf("%s: expected both names and the key, got %v", file, refusal.Context())
        }

        if true == strings.Contains(fmt.Sprint(refusal.Context()), "hunter2") {
            t.Fatalf("%s: expected no other key's value in the refusal", file)
        }
    }
}

func TestLoad_AdmitsAnEnvironmentFileThatRepeatsTheName(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":            "MELODY_ENV=prod\n",
        ".env.prod":       "MELODY_ENV=prod\n",
        ".env.prod.local": "MELODY_ENV= prod\n",
    })

    if _, loadErr := source.Load(context.Background()); nil != loadErr {
        t.Fatalf("expected the same name admitted, got %v", loadErr)
    }
}

func TestLoad_RefusesARenameOfADefaultedName(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":     "APP_NAME=shop\n",
        ".env.dev": "MELODY_ENV=prod\n",
    })

    _, loadErr := source.Load(context.Background())

    refusal := findEnvironmentSourceError(loadErr, "a per-environment env file renames the environment")
    if nil == refusal || "dev" != refusal.Context()["selectedEnvironment"] || "prod" != refusal.Context()["overwritingEnvironment"] {
        t.Fatalf("expected the defaulted name's rename refused, got %v", loadErr)
    }

    admitted := writeDotEnvFiles(t, map[string]string{
        ".env":     "APP_NAME=shop\n",
        ".env.dev": "MELODY_ENV=dev\n",
    })

    if _, admittedErr := admitted.Load(context.Background()); nil != admittedErr {
        t.Fatalf("expected .env.dev naming dev admitted, got %v", admittedErr)
    }
}

func TestLoad_ComparesTheTrimmedEnvironmentName(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":      "MELODY_ENV=prod\n",
        ".env.prod": "MELODY_ENV=\" prod \"\n",
    })

    if _, loadErr := source.Load(context.Background()); nil != loadErr {
        t.Fatalf("expected a padded repeat of the name admitted, got %v", loadErr)
    }
}

func TestLoad_ReportsAReferencedRenameByItsKeys(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":      "MELODY_ENV=prod\nDB_PASSWORD=hunter2\n",
        ".env.prod": "MELODY_ENV=${DB_PASSWORD}\n",
    })

    _, loadErr := source.Load(context.Background())

    refusal := findEnvironmentSourceError(loadErr, "a per-environment env file renames the environment")
    if nil == refusal || "[DB_PASSWORD]" != fmt.Sprint(refusal.Context()["overwritingEnvironmentAssembledFrom"]) {
        t.Fatalf("expected the rename reported by its keys, got %v", loadErr)
    }

    if true == strings.Contains(fmt.Sprintf("%v %v", loadErr, refusal.Context()), "hunter2") {
        t.Fatalf("expected the referenced value out of the refusal, got %v", refusal.Context())
    }
}

func TestLoad_ReportsAnEmptiedNameAsEmpty(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":      "MELODY_ENV=prod\n",
        ".env.prod": "MELODY_ENV=\n",
    })

    _, loadErr := source.Load(context.Background())

    refusal := findEnvironmentSourceError(loadErr, "a per-environment env file renames the environment")
    if nil == refusal || "" != refusal.Context()["overwritingEnvironment"] {
        t.Fatalf("expected the emptied name reported empty, got %v", loadErr)
    }
}

func TestLoad_ComparesTheEnvironmentNameAfterTheReferencesAreExpanded(t *testing.T) {
    for target, refused := range map[string]bool{"prod": false, "dev": true} {
        source := writeDotEnvFiles(t, map[string]string{
            ".env":      "MELODY_ENV=prod\n",
            ".env.prod": "MELODY_ENV=${TARGET}\nTARGET=" + target + "\n",
        })

        _, loadErr := source.Load(context.Background())
        if refused != (nil != findEnvironmentSourceError(loadErr, "a per-environment env file renames the environment")) {
            t.Fatalf("TARGET=%s: expected refused %v, got %v", target, refused, loadErr)
        }
    }
}

func TestLoad_RefusesMalformedBracedReference(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "DSN=mysql://root:${DB-PASS}@db/app\n",
    })

    _, loadErr := source.Load(context.Background())
    if nil == loadErr {
        t.Fatalf("expected the malformed braced reference to be refused")
    }
    if false == strings.Contains(loadErr.Error(), "malformed reference in env file value") {
        t.Fatalf("expected the malformed reference report, got: %v", loadErr)
    }
    if true == strings.Contains(loadErr.Error(), "DB-PASS") {
        t.Fatalf("expected the braced content to stay out of the error")
    }
}

func TestLoad_ParseFailureCarriesNoFileContent(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "BROKEN$KEY=x\nDB_PASSWORD=hunter2\n",
    })

    _, loadErr := source.Load(context.Background())
    if nil == loadErr {
        t.Fatalf("expected the malformed variable name to fail the parse")
    }

    renderedLogContext := fmt.Sprintf("%v", exception.LogContext(loadErr, exception.LogContextOptions{}))
    if true == strings.Contains(renderedLogContext, "hunter2") {
        t.Fatalf("expected the neighboring credential to stay out of the rendered log context: %s", renderedLogContext)
    }
    if true == strings.Contains(renderedLogContext, "\x00") {
        t.Fatalf("expected the marker bytes to stay out of the rendered log context")
    }
}

func TestLoad_EnvironmentNameWindowIsNamed(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":      "MELODY_ENV=$PICKED_ENV\n",
        ".env.prod": "PICKED_ENV=prod\n",
    })

    _, loadErr := source.Load(context.Background())
    if nil == loadErr {
        t.Fatalf("expected the out-of-window reference to be refused")
    }
    if false == strings.Contains(loadErr.Error(), ".env and .env.local") {
        t.Fatalf("expected the window to be named, got: %v", loadErr)
    }
}

func TestEnvironmentSource_ResolvesReferenceAcrossFiles(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":       "DB_USER=app\nDB_PASS=secret\n",
        ".env.local": "DSN=postgres://${DB_USER}:${DB_PASS}@db/app\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "postgres://app:secret@db/app" != values["DSN"] {
        t.Fatalf("expected the cross-file references to resolve, got %q", values["DSN"])
    }
}

func TestEnvironmentSource_ResolvesForwardReferenceAcrossFiles(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":       "DSN=postgres://${DB_USER}@db/app\n",
        ".env.local": "DB_USER=app\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "postgres://app@db/app" != values["DSN"] {
        t.Fatalf("expected the forward reference to resolve, got %q", values["DSN"])
    }
}

func TestEnvironmentSource_FailsOnUndefinedReference(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "DSN=postgres://${DB_USER}@db/app\n",
    })

    _, loadErr := source.Load(context.Background())
    if nil == loadErr {
        t.Fatalf("expected an undefined reference to fail the boot")
    }

    if false == strings.Contains(loadErr.Error(), "undefined key referenced in env file") {
        t.Fatalf("unexpected error: %s", loadErr.Error())
    }
}

func TestEnvironmentSource_FailsOnSelfReference(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "PATH_LIST=${PATH_LIST}:/opt/bin\n",
    })

    _, loadErr := source.Load(context.Background())
    if nil == loadErr {
        t.Fatalf("expected a self reference to fail the boot")
    }

    if false == strings.Contains(loadErr.Error(), "references itself") {
        t.Fatalf("unexpected error: %s", loadErr.Error())
    }
}

func TestEnvironmentSource_FailsOnMutualReference(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":       "LEFT=${RIGHT}\n",
        ".env.local": "RIGHT=${LEFT}\n",
    })

    _, loadErr := source.Load(context.Background())
    if nil == loadErr {
        t.Fatalf("expected a mutual reference to fail the boot")
    }

    if false == strings.Contains(loadErr.Error(), "circular reference between env file keys") {
        t.Fatalf("unexpected error: %s", loadErr.Error())
    }
}

func TestEnvironmentSource_KeepsEscapedDollarAsData(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "PASSWORD=pa\\$sword\nQUOTED=\"pa\\$s2\"\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "pa$sword" != values["PASSWORD"] {
        t.Fatalf("expected the escaped dollar to survive as data, got %q", values["PASSWORD"])
    }

    if "pa$s2" != values["QUOTED"] {
        t.Fatalf("expected the escaped dollar in a quoted value to survive as data, got %q", values["QUOTED"])
    }
}

func TestEnvironmentSource_LeavesSingleQuotedValueLiteral(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "DB_USER=app\nTEMPLATE='${DB_USER}'\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "${DB_USER}" != values["TEMPLATE"] {
        t.Fatalf("expected a single-quoted value to stay literal, got %q", values["TEMPLATE"])
    }
}

func TestEnvironmentSource_KeepsDollarThatOpensNoReference(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "AMOUNT=100$\nPRICE=$ 20\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "100$" != values["AMOUNT"] {
        t.Fatalf("expected a trailing dollar to stay data, got %q", values["AMOUNT"])
    }

    if "$ 20" != values["PRICE"] {
        t.Fatalf("expected a dollar followed by a space to stay data, got %q", values["PRICE"])
    }
}

func TestEnvironmentSource_ResolvesBareAndChainedReferences(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":       "HOST=db\nPORT=5432\nAUTHORITY=$HOST:$PORT\n",
        ".env.local": "DSN=postgres://${AUTHORITY}/app\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "db:5432" != values["AUTHORITY"] {
        t.Fatalf("expected the bare references to resolve, got %q", values["AUTHORITY"])
    }

    if "postgres://db:5432/app" != values["DSN"] {
        t.Fatalf("expected the chained reference to resolve, got %q", values["DSN"])
    }
}

func TestEnvironmentSource_ResolvesReferenceInsideTheEnvironmentName(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env":      "TARGET=prod\nMELODY_ENV=${TARGET}\n",
        ".env.prod": "APP_TAG=production\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "production" != values["APP_TAG"] {
        t.Fatalf("expected the environment file selected by the resolved name to be loaded, got %q", values["APP_TAG"])
    }

    if "prod" != values[EnvironmentNameKey] {
        t.Fatalf("expected the environment key itself to be resolved, got %q", values[EnvironmentNameKey])
    }
}

func TestEnvironmentSource_KeepsALowerCaseDollarSequenceAsData(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "DB_PASSWORD=pa$sword\nPRICE=$1.50\nMIXED=pa$sWORD\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("a value carrying a literal dollar failed the load: %s", loadErr.Error())
    }

    if "pa$sword" != values["DB_PASSWORD"] {
        t.Fatalf("expected the literal dollar to survive as data, got %q", values["DB_PASSWORD"])
    }

    if "$1.50" != values["PRICE"] {
        t.Fatalf("expected a dollar before a digit to survive as data, got %q", values["PRICE"])
    }

    if "pa$sWORD" != values["MIXED"] {
        t.Fatalf("expected a dollar before a lower-case letter to survive as data whatever follows it, got %q", values["MIXED"])
    }
}

func TestEnvironmentSource_StillResolvesAnUpperCaseReference(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "DB_USER=app\nBARE=$DB_USER\nBRACED=${DB_USER}-1\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "app" != values["BARE"] {
        t.Fatalf("expected the bare reference to resolve, got %q", values["BARE"])
    }

    if "app-1" != values["BRACED"] {
        t.Fatalf("expected the braced reference to resolve, got %q", values["BRACED"])
    }
}

func (instance *testEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    if nil != instance.err {
        return nil, instance.err
    }

    copied := make(map[string]string, len(instance.values))
    for key, value := range instance.values {
        copied[key] = value
    }

    return copied, nil
}

func TestMarkSecret_ReachesADotEnvValueAssembledFromTheMarkedKey(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "DB_PASSWORD=hunter2\nDB_HOST=db\nDSN=mysql://app:${DB_PASSWORD}@${DB_HOST}/app\nDSN_COPY=${DSN}\nOTHER=plain\n",
    })

    environment, environmentErr := NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("environment error: %v", environmentErr)
    }

    configuration, configurationErr := NewConfiguration(environment, t.TempDir(), ConfigurationConfig{EnvironmentKeys: []configcontract.EnvironmentKey{{Key: "DB_PASSWORD", Parameter: "database.password", Field: "ApplicationConfig.EnvironmentKeys"}}})
    if nil != configurationErr {
        t.Fatalf("configuration error: %v", configurationErr)
    }

    for _, key := range []string{"DSN", "DSN_COPY", "DB_HOST", "OTHER"} {
        configuration.RegisterRuntime("app."+strings.ToLower(key), "%env("+key+")%")
    }
    configuration.RegisterRuntime("database.dsn", "%env(DSN_COPY)%")

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("resolve error: %v", resolveErr)
    }

    if false == configuration.MarkSecret("database.password") {
        t.Fatalf("expected the marking to land")
    }

    for _, name := range []string{"app.dsn", "app.dsn_copy", "database.dsn"} {
        if false == configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected %s, assembled from the marked key, marked", name)
        }
    }

    for _, name := range []string{"app.db_host", "app.other"} {
        if true == configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected %s, which reads no marked key, unmarked", name)
        }
    }
}

func TestNewEnvironmentSource_EmptyBaseDirectoryReadsTheRootAndBaseDirectoryNamesASubdirectory(t *testing.T) {
    directory := t.TempDir()

    if writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte("PLACE=root\n"), 0o600); nil != writeErr {
        t.Fatalf("write root env file: %s", writeErr.Error())
    }

    if mkdirErr := os.Mkdir(filepath.Join(directory, "nested"), 0o700); nil != mkdirErr {
        t.Fatalf("create nested directory: %s", mkdirErr.Error())
    }

    if writeErr := os.WriteFile(filepath.Join(directory, "nested", ".env"), []byte("PLACE=nested\n"), 0o600); nil != writeErr {
        t.Fatalf("write nested env file: %s", writeErr.Error())
    }

    for baseDirectory, expected := range map[string]string{"": "root", ".": "root", "nested": "nested"} {
        values, loadErr := NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{BaseDirectory: baseDirectory}).Load(context.Background())
        if nil != loadErr {
            t.Fatalf("base dir %q: load: %s", baseDirectory, loadErr.Error())
        }

        if expected != values["PLACE"] {
            t.Fatalf("base dir %q: expected %q, got %q", baseDirectory, expected, values["PLACE"])
        }
    }
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

type cyclicOpenFileSystem struct{}

func (instance *cyclicOpenFileSystem) Open(name string) (fs.File, error) {
    return nil, newCyclicChainError()
}

func TestLoadOptionalDotEnvFile_ReturnsOnACyclicChainFromTheFileSystem(t *testing.T) {
    source := NewEnvironmentSource(&cyclicOpenFileSystem{}, EnvironmentSourceConfig{BaseDirectory: "."})

    var loadErr error
    assertReturnsOnACyclicChain(t, func() {
        loadErr = source.loadOptionalDotEnvFile(map[string]string{}, ".env")
    })

    if nil == loadErr {
        t.Fatal("expected the refusal of a file system that cannot be read")
    }
}

func TestEnvironmentSource_ALineOverTheCapIsRefusedNamingTheFieldAndTheLimit(t *testing.T) {
    directory := t.TempDir()
    if writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte("MELODY_X="+strings.Repeat("a", 1024*1024)+"\n"), 0o600); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }

    _, loadErr := NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{}).Load(context.Background())
    refusal := environmentSourceLineRefusal(loadErr)
    if nil == refusal || "EnvironmentSourceConfig.MaxLineBytes" != refusal.Context()["field"] || 1024*1024 != refusal.Context()["limit"] {
        t.Fatalf("expected the refusal to name the field and the limit, got %v", loadErr)
    }
}

func environmentSourceLineRefusal(err error) *exception.Error {
    for current := err; nil != current; current = errors.Unwrap(current) {
        if refusal, isRefusal := current.(*exception.Error); true == isRefusal && nil != refusal.Context()["field"] {
            return refusal
        }
    }

    return nil
}

func TestEnvironmentSource_MaxLineBytesBoundsALineAndIsJudgedAtConstruction(t *testing.T) {
    directory := t.TempDir()
    if writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte("MELODY_X="+strings.Repeat("a", 32)+"\n"), 0o600); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }

    _, loadErr := NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{MaxLineBytes: bound.Of(16)}).Load(context.Background())
    if refusal := environmentSourceLineRefusal(loadErr); nil == refusal || 16 != refusal.Context()["limit"] {
        t.Fatalf("expected the line refused at the configured limit, got %v", loadErr)
    }

    if _, loadErr = NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{MaxLineBytes: bound.Of(64)}).Load(context.Background()); nil != loadErr {
        t.Fatalf("expected the line read under a larger limit, got %v", loadErr)
    }

    for _, maxLineBytes := range []bound.Count{bound.Of(0), bound.UnlimitedCount()} {
        func() {
            defer func() {
                recovered := recover()
                if nil == recovered || false == strings.Contains(fmt.Sprintf("%v", exception.FromError(recovered.(error)).Context()), "EnvironmentSourceConfig.MaxLineBytes") {
                    t.Fatalf("expected %v refused naming the field, got %v", maxLineBytes, recovered)
                }
            }()

            NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{MaxLineBytes: maxLineBytes})
        }()
    }
}

func TestNewEnvironmentSource_ANilFileSystemIsRefusedAtConstructionNamingTheArgument(t *testing.T) {
    var recovered any
    func() {
        defer func() {
            recovered = recover()
        }()

        NewEnvironmentSource(nil, EnvironmentSourceConfig{})
    }()

    refusal, isRefusal := recovered.(*exception.Error)
    if false == isRefusal || "fileSystem" != refusal.Context()["argument"] {
        t.Fatalf("expected a refusal naming the argument, got %v", recovered)
    }
}

func TestEnvironmentSource_ALineOfExactlyMaxLineBytesIsRead(t *testing.T) {
    line := "MELODY_X=" + strings.Repeat("a", 7)
    for _, content := range []string{line + "\n", line + "\r\nMELODY_Y=1\n"} {
        directory := t.TempDir()
        if writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte(content), 0o600); nil != writeErr {
            t.Fatalf("write error: %v", writeErr)
        }

        values, loadErr := NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{MaxLineBytes: bound.Of(len(line))}).Load(context.Background())
        if nil != loadErr || "aaaaaaa" != values["MELODY_X"] {
            t.Fatalf("expected a line of exactly the limit read, got %v %v", values, loadErr)
        }

        _, loadErr = NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{MaxLineBytes: bound.Of(len(line) - 1)}).Load(context.Background())
        if refusal := environmentSourceLineRefusal(loadErr); nil == refusal || len(line)-1 != refusal.Context()["limit"] {
            t.Fatalf("expected a line one byte over the limit refused, got %v", loadErr)
        }
    }

    directory := t.TempDir()
    if writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte("A\n"), 0o600); nil != writeErr {
        t.Fatalf("write error: %v", writeErr)
    }

    if _, loadErr := NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{MaxLineBytes: bound.Of(1)}).Load(context.Background()); nil != environmentSourceLineRefusal(loadErr) {
        t.Fatalf("expected a one byte line read under a one byte limit, got %v", loadErr)
    }
}

func TestEnvironmentSource_ASecondStatementOnALineKeepsItsSingleQuotedValueLiteral(t *testing.T) {
    source := writeDotEnvFiles(t, map[string]string{
        ".env": "A=\"x\" B='pa$SWORD'\n",
    })

    values, loadErr := source.Load(context.Background())
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if "x" != values["A"] || "pa$SWORD" != values["B"] {
        t.Fatalf("expected both statements read, the single-quoted one literal, got %q", values)
    }
}

func TestLoad_ARefusalOfAnUnquotedValueNamesOnlyTheKeyGodotenvRewrote(t *testing.T) {
    for _, content := range []string{
        "DB_PASSWORD=caf\xe9\nAPP_MARK=�$APP_NAME\nAPP_NAME=shop\n",
        "DB_PASSWORD=caf\xe9\nAPP_MARK=�${APP_NAME}\nAPP_NAME=shop\n",
        "DB_PASSWORD=caf\xe9\nAPP_MARK=\"�\\nline\"\n",
        "DB_PASSWORD=caf\xe9\nAPP_MARK=�\\$x\n",
    } {
        _, loadErr := writeDotEnvFiles(t, map[string]string{".env": "MELODY_ENV=dev\n" + content}).Load(context.Background())

        refusal := findEnvironmentSourceError(loadErr, "an unquoted env value is not valid UTF-8")
        if nil == refusal || "[DB_PASSWORD]" != fmt.Sprint(refusal.Context()["environmentKeys"]) {
            t.Fatalf("%q: expected the refusal naming DB_PASSWORD alone, got %v %v", content, loadErr, refusal)
        }
    }
}

func TestEnvironmentSource_ReadsCommentsAndEscapedQuotes(t *testing.T) {
    for line, expected := range map[string]string{
        `KEY=shop # dev only, see issue #12`:   "shop # dev only, see issue",
        `KEY=pa#ss#word`:                       "pa#ss#word",
        `KEY="a # b #c" # note #d`:             "a # b #c",
        `KEY="she said \"hi\""`:                `she said "hi"`,
        `KEY="\"hi\" she said" # note "x\""`:   `"hi" she said`,
        `KEY='it\'s'`:                          `it\'s`,
        `KEY='it\''`:                           `it\'`,
        `KEY="it\\"s"`:                         `it\"s`,
        `KEY="CORP\radu"`:                      "CORP\radu",
        `KEY='CORP\radu'`:                      `CORP\radu`,
        "KEY=\"first \\\"line\\\"\nsecond\\\"\"": "first \"line\"\nsecond\"",
    } {
        source := NewEnvironmentSource(fstest.MapFS{".env": &fstest.MapFile{Data: []byte(line + "\n")}}, EnvironmentSourceConfig{})

        values, loadErr := source.Load(context.Background())
        if nil != loadErr || expected != values["KEY"] {
            t.Errorf("%s: expected %q, got %q, %v", line, expected, values["KEY"], loadErr)
        }
    }
}

func TestEnvironmentSource_AnUndefinedReferenceWithoutBracesIsNotSpelled(t *testing.T) {
    for content, expected := range map[string]string{
        "DB_PASSWORD=s3cr$TOPSECRET99\n": "",
        "DSN=postgres://${DB_USER}@db\n": "DB_USER",
    } {
        _, loadErr := writeDotEnvFiles(t, map[string]string{".env": content}).Load(context.Background())
        if nil == loadErr {
            t.Fatalf("expected %q refused", content)
        }

        record := fmt.Sprint(exception.LogContext(loadErr, exception.LogContextOptions{}))
        if true == strings.Contains(record, "TOPSECRET99") || false == strings.Contains(record, expected) {
            t.Fatalf("expected only a braced name in the record, got %s", record)
        }
    }
}
