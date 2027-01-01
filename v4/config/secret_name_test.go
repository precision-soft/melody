package config

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "sync"
    "sync/atomic"
    "testing"

    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/configseam"
)

func newSecretNameConfiguration(t *testing.T, values map[string]string, keys []configcontract.EnvironmentKey, patterns []string) *Configuration {
    t.Helper()

    return newSecretNameConfigurationFrom(t, values, ConfigurationConfig{EnvironmentKeys: keys, SecretNamePatterns: patterns})
}

func newSecretNameConfigurationFrom(t *testing.T, values map[string]string, configurationConfig ConfigurationConfig) *Configuration {
    t.Helper()

    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: values})
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := NewConfiguration(environment, "/tmp/melody", configurationConfig)
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    return configuration
}

func TestConfiguration_AParameterNamedLikeACredentialIsMarkedWithoutADeclaration(t *testing.T) {
    configuration := newSecretNameConfiguration(
        t,
        map[string]string{"APP_AMQP_DSN": "amqp://guest:guest@rabbitmq/", "BILLING_API_TOKEN": "t0k3n", "APP_TITLE": "shop"},
        []configcontract.EnvironmentKey{applicationKey("APP_AMQP_DSN", "app.amqp.dsn", ""), applicationKey("APP_TITLE", "app.title", ""), applicationKey("APP_WEBHOOK_TOKEN", "app.webhook_signature", "unset-in-the-artifacts")},
        nil,
    )
    configuration.RegisterRuntime("app.Smtp.Password", "hunter2")
    configuration.RegisterRuntime("billing.authorization", "Bearer %env(BILLING_API_TOKEN)%")
    configuration.RegisterRuntime("app.passwordless_page", "/account/passwordless")
    mustResolve(t, configuration)

    for _, name := range []string{"app.amqp.dsn", "app.Smtp.Password", "billing.authorization", "app.webhook_signature"} {
        if false == configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected %s marked by its name or the name it reads", name)
        }
    }

    if false == configuration.secretEnvironmentKeys["APP_AMQP_DSN"] || false == configuration.secretEnvironmentKeys["BILLING_API_TOKEN"] || false == configuration.secretEnvironmentKeys["APP_WEBHOOK_TOKEN"] {
        t.Fatalf("expected the keys marked by their names, got %v", configuration.secretEnvironmentKeys)
    }

    for _, name := range []string{"app.title", "app.passwordless_page"} {
        if true == configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected %s, whose words match no pattern, left in clear", name)
        }
    }
}

func TestConfiguration_TheMarkByNamePropagatesThroughATemplateThatReadsIt(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{}, nil, nil)
    configuration.RegisterRuntime("database.url", "postgres://app:%db.password%@db/app")
    configuration.RegisterRuntime("database.label", "primary %database.url%")
    configuration.RegisterRuntime("db.password", "hunter2")
    mustResolve(t, configuration)

    if false == configuration.MustGet("database.url").IsSecret() || false == configuration.MustGet("database.label").IsSecret() {
        t.Fatalf("expected the mark by name carried through every template that reads it")
    }
}

func TestConfiguration_AnEmptyPatternListMarksNothingByName(t *testing.T) {
    configuration := newSecretNameConfiguration(
        t,
        map[string]string{"APP_AMQP_DSN": "amqp://guest:guest@rabbitmq/"},
        []configcontract.EnvironmentKey{applicationKey("APP_AMQP_DSN", "app.amqp.dsn", "")},
        []string{},
    )
    configuration.RegisterRuntime("db.password", "hunter2")
    mustResolve(t, configuration)

    if true == configuration.MustGet("app.amqp.dsn").IsSecret() || true == configuration.MustGet("db.password").IsSecret() {
        t.Fatalf("expected an empty pattern list to mark nothing by name")
    }
}

func TestConfiguration_TheFrameworkSecretStaysMarkedWithThePatternsOff(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{"MELODY_SECRET": strings.Repeat("s", 32)}, nil, []string{})
    mustResolve(t, configuration)

    if false == configuration.MustGet("kernel.secret").IsSecret() {
        t.Fatalf("expected the framework secret marked by its table's flag, not only by the name patterns")
    }
}

func TestConfiguration_AnExplicitMarkStandsWithThePatternsOff(t *testing.T) {
    secretKey := applicationKey("APP_SIGNING", "app.signing", "")
    secretKey.Secret = true

    configuration := newSecretNameConfiguration(t, map[string]string{"APP_SIGNING": "s"}, []configcontract.EnvironmentKey{secretKey}, []string{})
    configuration.RegisterRuntimeSecret("app.vault", "v")
    configuration.RegisterRuntime("app.seed", "x")
    configuration.MarkSecret("app.seed")
    mustResolve(t, configuration)

    for _, name := range []string{"app.signing", "app.vault", "app.seed"} {
        if false == configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected the explicit mark on %s to stand with the patterns off", name)
        }
    }
}

func TestConfiguration_MarkPublic_WithdrawsTheMarkAPatternPutOnAParameterAndItsFeedingKey(t *testing.T) {
    configuration := newSecretNameConfiguration(
        t,
        map[string]string{"APP_ENCRYPT_CURRENT_KEY": "2026-12"},
        []configcontract.EnvironmentKey{applicationKey("APP_ENCRYPT_CURRENT_KEY", "app.encrypt.current_key", "")},
        nil,
    )
    configuration.RegisterRuntime("app.encrypt.label", "key %app.encrypt.current_key%")

    if false == configuration.MustGet("app.encrypt.current_key").IsSecret() {
        t.Fatalf("expected the key id marked by its name first")
    }

    configuration.MarkPublic("app.encrypt.current_key")
    mustResolve(t, configuration)

    if true == configuration.MustGet("app.encrypt.current_key").IsSecret() || true == configuration.MustGet("app.encrypt.label").IsSecret() || true == configuration.secretEnvironmentKeys["APP_ENCRYPT_CURRENT_KEY"] {
        t.Fatalf("expected the parameter, its reader and its feeding key in clear, keys %v", configuration.secretEnvironmentKeys)
    }
}

func TestConfiguration_MarkPublic_LeavesAnExplicitMarkAndAMarkCarriedFromASecretStanding(t *testing.T) {
    secretKey := applicationKey("APP_API_KEY", "app.api_key", "")
    secretKey.Secret = true

    configuration := newSecretNameConfiguration(t, map[string]string{"APP_API_KEY": "k"}, []configcontract.EnvironmentKey{secretKey}, nil)
    configuration.RegisterRuntime("app.password", "hunter2")
    configuration.RegisterRuntime("app.signing_key", "sig-%app.password%")
    configuration.RegisterRuntime("app.later_token", "t")

    configuration.MarkPublic("app.api_key")
    configuration.MarkPublic("app.signing_key")
    configuration.MarkPublic("app.unregistered_token")
    configuration.RegisterRuntime("app.unregistered_token", "u")
    mustResolve(t, configuration)

    if false == configuration.MustGet("app.api_key").IsSecret() || false == configuration.secretEnvironmentKeys["APP_API_KEY"] {
        t.Fatalf("expected the key declared Secret to stay marked")
    }

    if false == configuration.MustGet("app.signing_key").IsSecret() {
        t.Fatalf("expected a public name that reads a secret to stay marked")
    }

    if false == configuration.MustGet("app.later_token").IsSecret() {
        t.Fatalf("expected a name not made public to stay marked through the rebuild")
    }

    if true == configuration.MustGet("app.unregistered_token").IsSecret() {
        t.Fatalf("expected a name made public before its registration to be registered in clear")
    }
}

func TestCompileSecretNamePatterns_RefusesAMalformedPatternNamingItsIndex(t *testing.T) {
    for _, testCase := range []struct {
        pattern string
        reason  string
    }{
        {"", "the pattern is empty"},
        {"   ", "the pattern is empty"},
        {"*", "the pattern names no word"},
        {"**KEY", "two wildcards stand next to each other"},
        {"_KEY", "a separator stands without a word on one side"},
        {"API__KEY", "a separator stands without a word on one side"},
        {"KEY_", "a separator stands without a word on one side"},
        {"*API KEY", "only letters, _, ., - and * are allowed, a digit separating the words of a name"},
        {"*S3_KEY", "only letters, _, ., - and * are allowed, a digit separating the words of a name"},
        {"API--KEY", "a separator stands without a word on one side"},
    } {
        _, compileErr := compileSecretNamePatterns([]string{"*SECRET*", testCase.pattern}, "ApplicationConfig.SecretNamePatterns")

        var refusal *exception.Error
        if false == errors.As(compileErr, &refusal) || "a secret name pattern is malformed" != refusal.Message() {
            t.Fatalf("%q: expected the malformed refusal, got %v", testCase.pattern, compileErr)
        }

        if 1 != refusal.Context()["index"] || "ApplicationConfig.SecretNamePatterns" != refusal.Context()["field"] || testCase.reason != refusal.Context()["reason"] {
            t.Fatalf("%q: expected index 1 and %q, got %v", testCase.pattern, testCase.reason, refusal.Context())
        }
    }
}

func TestSecretNamePattern_MatchesWholeWordsCaseInsensitively(t *testing.T) {
    for _, testCase := range []struct {
        pattern string
        name    string
        matches bool
    }{
        {"*_KEY", "S3_SECRET_KEY", true},
        {"*_KEY", "app.s3.access_key", true},
        {"*_KEY", "APP_ENCRYPT_KEYS", false},
        {"*_KEY", "APP_KEY_ID", false},
        {"*_KEY", "KEY", true},
        {"*SECRET*", "app.jwt.previous_secret", true},
        {"*SECRET*", "APP_SECRETARY_NAME", false},
        {"*_DSN", "AMQP_DSN", true},
        {"APP_*_TOKEN", "app.metrics.token", true},
        {"APP_*_TOKEN", "melody.metrics.token", false},
        {"*PASSWORD*", "app.smtp.Password", true},
        {"*PASSWORD*", "dbPassword", true},
        {"*_KEY", "apiKey", true},
        {"*_KEY", "app.apiKey", true},
        {"*_KEY", "API_KEY_1", true},
        {"*_KEY", "API_KEY2", true},
        {"*_KEY", "app.api-key", true},
        {"*_key", "APP_KEY", true},
        {"*api-key*", "APP_API_KEY_ID", true},
        {"*apiKey*", "app.api_key.id", true},
        {"*SECRET*", "APP_SECRETS", false},
        {"*SECRET*", "CLIENTSECRET", false},
        {"*PASSWORD*", "app.smtp.PassWord", false},
        {"*TOKEN*", "myAPIToken", true},
        {"*SECRET*", "JWTSecret", true},
        {"*TOKEN*", "HTTPToken", true},
        {"*SECRET*", "clientIDSecret", true},
        {"*SECRET*", "stripeAPISecret", true},
        {"*PASSWORD*", "dbURLPassword", true},
        {"*APIKEY*", "APIKeyId", true},
        {"*_KEY", "APIKeyId", false},
        {"*SECRET*", "APISecretary", false},
        {"*JWTSecret*", "JWT_SECRET", true},
        {"*JWTSecret*", "JWTSECRET", true},
        {"*_KEY", "API_KEY_V2", true},
        {"*_KEY", "apiKeyV2", true},
        {"*_KEY", "API_KEY_VERSION", false},
    } {
        compiled, compileErr := compileSecretNamePatterns([]string{testCase.pattern}, "field")
        if nil != compileErr {
            t.Fatalf("%q: unexpected refusal: %v", testCase.pattern, compileErr)
        }

        if testCase.matches != compiled[0].matches(testCase.name) {
            t.Fatalf("%q over %q: expected %v", testCase.pattern, testCase.name, testCase.matches)
        }
    }
}

func TestSecretNamePattern_AdmitsTheLettersOfAnyScriptAsANameDoes(t *testing.T) {
    for _, testCase := range []struct {
        pattern string
        name    string
        matches bool
    }{
        {"*CONTRASEÑA*", "APP_CONTRASEÑA", true},
        {"*CONTRASEÑA*", "app.contraseña", true},
        {"*geheimSchlüssel*", "GEHEIM_SCHLÜSSEL", true},
        {"*CONTRASEÑA*", "APP_CONTRASENA", false},
    } {
        compiled, compileErr := compileSecretNamePatterns([]string{testCase.pattern}, "field")
        if nil != compileErr {
            t.Fatalf("%q: unexpected refusal: %v", testCase.pattern, compileErr)
        }

        if testCase.matches != compiled[0].matches(testCase.name) {
            t.Fatalf("%q over %q: expected %v", testCase.pattern, testCase.name, testCase.matches)
        }
    }
}

func TestDefaultSecretNamePatterns_OverTheFrameworksOwnKeysMarkExactlyTheListedOnes(t *testing.T) {
    expected := []string{SecretKey, KernelSecret}

    compiled, compileErr := compileSecretNamePatterns(nil, "field")
    if nil != compileErr {
        t.Fatalf("unexpected refusal: %v", compileErr)
    }

    names := []string{KernelProjectDirectory, KernelLogsDirectory, KernelCacheDirectory}
    for _, key := range frameworkEnvironmentKeys() {
        names = append(names, key.Key, key.Parameter)
    }

    matched := make([]string, 0)
    for _, name := range names {
        for _, pattern := range compiled {
            if true == pattern.matches(name) {
                matched = append(matched, name)

                break
            }
        }
    }

    if strings.Join(expected, ",") != strings.Join(matched, ",") {
        t.Fatalf("expected the default patterns to mark %v of the framework's own names, got %v", expected, matched)
    }

    configuration := newSecretNameConfiguration(t, map[string]string{}, nil, nil)
    mustResolve(t, configuration)
    for _, name := range configuration.Names() {
        if (KernelSecret == name) != configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected the framework secret alone marked, %s is %t", name, configuration.MustGet(name).IsSecret())
        }
    }
}

func TestDefaultSecretNamePatterns_AnswersACopyOfTheCallersOwn(t *testing.T) {
    patterns := DefaultSecretNamePatterns()
    patterns[0] = "changed"

    if "*SECRET*" != DefaultSecretNamePatterns()[0] || 23 != len(DefaultSecretNamePatterns()) {
        t.Fatalf("expected the twenty-three defaults untouched, got %v", DefaultSecretNamePatterns())
    }
}

func TestDefaultSecretNamePatterns_CoverPluralsJoinedAndShortFormsAndSuffixedKeys(t *testing.T) {
    compiled, compileErr := compileSecretNamePatterns(nil, "field")
    if nil != compileErr {
        t.Fatalf("unexpected refusal: %v", compileErr)
    }

    matchesAny := func(name string) bool {
        for _, pattern := range compiled {
            if true == pattern.matches(name) {
                return true
            }
        }

        return false
    }

    for _, name := range []string{"APP_SECRETS", "AWS_CREDENTIALS", "TOKENS", "APP_PASSWORDS", "APP_PASSWD", "APIKEY", "APP_PRIVATE_KEY_PEM", "DATABASE_URL", "API_KEY_1", "apiKey", "dbPassword", "app.api-key", "MYSQL_DSN", "myAPIToken", "JWTSecret", "HTTPToken", "clientIDSecret", "stripeAPISecret", "dbURLPassword", "API_KEY_V2", "STRIPE_API_KEY_LIVE", "APP_KEY_ID", "app.signing_key.current", "APP_ENCRYPT_KEYS", "JWT_KEYS", "PGPASSWORD"} {
        if false == matchesAny(name) {
            t.Errorf("expected the defaults to match %s", name)
        }
    }

    for _, name := range []string{"CLIENTSECRET", "APP_SECRETARY_NAME", "APP_KEYBOARD_LAYOUT", "APP_KEYSTROKE_DELAY", "MONKEY_PATCH", "REDIS_URL", "DSNX"} {
        if true == matchesAny(name) {
            t.Errorf("expected the defaults to leave %s alone", name)
        }
    }
}

func TestDefaultSecretNamePatterns_MarkTheKnownOperationalNamesMarkPublicExempts(t *testing.T) {
    overMarked := []string{"MAX_TOKENS", "CORS_ALLOW_CREDENTIALS", "http.cors.allow_credentials", "secretsManager", "KEY_1", "sortKey", "s3Key"}

    configuration := newSecretNameConfiguration(t, map[string]string{}, nil, nil)
    for _, name := range overMarked {
        configuration.RegisterRuntime(name, "1")
        if false == configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected the defaults to mark %s", name)
        }

        configuration.MarkPublic(name)
        if true == configuration.MustGet(name).IsSecret() {
            t.Fatalf("expected the public mark to exempt %s", name)
        }
    }
}

func TestConfiguration_MarkPublic_ExemptsAKeyOfTheArtifactsDeclaredAfterTheCall(t *testing.T) {
    for _, publicName := range []string{"melody.x.access_key", "MELODY_X_ACCESS_KEY"} {
        configuration := newSecretNameConfiguration(t, map[string]string{"MELODY_X_ACCESS_KEY": "AKIAEXAMPLE"}, nil, nil)
        configuration.RegisterRuntime("app.x.header", "id %env(MELODY_X_ACCESS_KEY)%")

        configuration.MarkPublic(publicName)

        declareErr := configuration.DeclareEnvironmentKey("x", configcontract.EnvironmentKey{Key: "MELODY_X_ACCESS_KEY", Parameter: "melody.x.access_key", Field: "x.ModuleConfig.AccessKey", Default: "AKIADEFAULT"})
        if nil != declareErr {
            t.Fatalf("%s: unexpected declaration error: %v", publicName, declareErr)
        }
        mustResolve(t, configuration)

        if true == configuration.MustGet("melody.x.access_key").IsSecret() || true == configuration.MustGet("app.x.header").IsSecret() || true == configuration.secretEnvironmentKeys["MELODY_X_ACCESS_KEY"] {
            t.Fatalf("%s: expected the key declared after the public mark, its parameter and its reader in clear, keys %v", publicName, configuration.secretEnvironmentKeys)
        }
    }
}

func TestConfiguration_MarkPublic_LeavesAKeyDeclaredSecretAfterTheCallMarked(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{"MELODY_X_ACCESS_KEY": "AKIAEXAMPLE"}, nil, nil)
    configuration.MarkPublic("melody.x.access_key")

    declareErr := configuration.DeclareEnvironmentKey("x", configcontract.EnvironmentKey{Key: "MELODY_X_ACCESS_KEY", Parameter: "melody.x.access_key", Field: "x.ModuleConfig.AccessKey", Secret: true})
    if nil != declareErr {
        t.Fatalf("unexpected declaration error: %v", declareErr)
    }
    mustResolve(t, configuration)

    if false == configuration.MustGet("melody.x.access_key").IsSecret() || false == configuration.secretEnvironmentKeys["MELODY_X_ACCESS_KEY"] {
        t.Fatalf("expected the explicit mark to stand over the public name")
    }
}

func TestConfiguration_MarkPublic_AnswersWhetherTheNameNamesAParameterOrAKey(t *testing.T) {
    configuration := newSecretNameConfiguration(
        t,
        map[string]string{"APP_SORT_KEY": "name", "BILLING_API_TOKEN": "t"},
        []configcontract.EnvironmentKey{applicationKey("APP_SORT_KEY", "app.sort_key", ""), applicationKey("APP_WEBHOOK_TOKEN", "app.webhook_token", "unset")},
        nil,
    )

    for name, names := range map[string]bool{"app.sort_key": true, "APP_SORT_KEY": true, "APP_WEBHOOK_TOKEN": true, "BILLING_API_TOKEN": true, "APP.SORT_KEY": false, "app.sort_kye": false} {
        if names != configuration.MarkPublic(name) {
            t.Fatalf("expected MarkPublic(%q) to answer %v", name, names)
        }
    }
}

func TestConfiguration_MarkPublic_RefusesOnceTheApplicationServes(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{}, nil, nil)
    configuration.RegisterRuntime("app.title_key", "shop")
    mustResolve(t, configuration)
    configuration.MarkServing(configseam.NewToken())

    defer func() {
        refusal, _ := recover().(*exception.Error)
        if nil == refusal || "cannot mark a name public once the application has begun serving" != refusal.Message() || "app.title_key" != refusal.Context()["name"] {
            t.Fatalf("expected the serving refusal, got %v", refusal)
        }

        if false == configuration.MustGet("app.title_key").IsSecret() {
            t.Fatalf("expected the refused call to change no mark")
        }
    }()

    configuration.MarkPublic("app.title_key")
}

func TestConfiguration_MarkPublic_NeverWithdrawsAStandingMarkFromAConcurrentReader(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{"BILLING_API_TOKEN": "t"}, nil, nil)
    configuration.RegisterRuntimeSecret("app.vault", "v")
    configuration.RegisterRuntime("app.signing_token", "s")
    configuration.RegisterRuntime("billing.authorization", "Bearer %env(BILLING_API_TOKEN)%")
    for index := 0; index < 200; index++ {
        configuration.RegisterRuntime(fmt.Sprintf("app.setting_%d", index), "x")
    }
    mustResolve(t, configuration)

    readParameters := []configcontract.Parameter{configuration.MustGet("app.vault"), configuration.MustGet("app.signing_token"), configuration.MustGet("billing.authorization")}

    var withdrawn atomic.Int64
    stop := make(chan struct{})
    readers := sync.WaitGroup{}
    for range 4 {
        readers.Add(1)
        go func() {
            defer readers.Done()
            for {
                select {
                case <-stop:
                    return
                default:
                }

                for _, parameter := range readParameters {
                    if false == parameter.IsSecret() {
                        withdrawn.Add(1)
                    }
                }
            }
        }()
    }

    for index := 0; index < 300; index++ {
        configuration.MarkPublic("app.setting_1")
    }
    close(stop)
    readers.Wait()

    if 0 != withdrawn.Load() {
        t.Fatalf("expected no reader to see a standing mark withdrawn, %d reads did", withdrawn.Load())
    }
}

func TestConfiguration_AKeyMarkedByItsNameMarksItsOverriddenParameterAsSecretTrueDoes(t *testing.T) {
    for _, testCase := range []struct {
        key      string
        explicit bool
    }{
        {"MELODY_MOD_DB_PASSWORD", false},
        {"MELODY_MOD_VAULT", true},
    } {
        configuration := newSecretNameConfigurationFrom(t, map[string]string{testCase.key: "from-env"}, ConfigurationConfig{ParameterOverrides: map[string]string{"app.db.pass": "from-vault-literal"}})
        configuration.RegisterRuntime("app.title", "shop")

        declareErr := configuration.DeclareEnvironmentKey("mod", configcontract.EnvironmentKey{Key: testCase.key, Parameter: "app.db.pass", Field: "mod.ModuleConfig.Password", Secret: testCase.explicit})
        if nil != declareErr {
            t.Fatalf("%s: unexpected declaration error: %v", testCase.key, declareErr)
        }
        mustResolve(t, configuration)

        if false == configuration.MustGet("app.db.pass").IsSecret() {
            t.Fatalf("%s: expected the overridden parameter marked at the declaration", testCase.key)
        }

        configuration.MarkPublic("app.title")

        if false == configuration.MustGet("app.db.pass").IsSecret() || false == configuration.secretEnvironmentKeys[testCase.key] {
            t.Fatalf("%s: expected the overridden parameter and its key marked after a rebuild", testCase.key)
        }
    }
}

func TestConfiguration_AnOverriddenFrameworkParameterKeepsTheMarkItsNameCarries(t *testing.T) {
    configuration := newSecretNameConfigurationFrom(t, map[string]string{}, ConfigurationConfig{SecretNamePatterns: []string{"*ADDRESS*"}, ParameterOverrides: map[string]string{KernelHttpAddress: ":9999"}})
    configuration.RegisterRuntime("app.title", "shop")
    mustResolve(t, configuration)

    if false == configuration.MustGet(KernelHttpAddress).IsSecret() {
        t.Fatalf("expected the overridden parameter marked by its name")
    }

    configuration.MarkPublic("app.title")

    if false == configuration.MustGet(KernelHttpAddress).IsSecret() {
        t.Fatalf("expected the overridden parameter still marked after a rebuild")
    }
}

func TestConfiguration_AParameterNoKeyFeedsIsMarkedByItsNameAtConstruction(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{}, nil, []string{"KERNEL_PROJECT_DIRECTORY"})

    if false == configuration.MustGet(KernelProjectDirectory).IsSecret() {
        t.Fatalf("expected the construction pass to mark a framework parameter a pattern matches")
    }
}

func TestConfiguration_ADeclaredParameterIsMarkedByItsNameAlthoughItsKeyIsNot(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{}, []configcontract.EnvironmentKey{applicationKey("APP_VAULT", "app.vault_token", "unset")}, nil)

    if false == configuration.MustGet("app.vault_token").IsSecret() || false == configuration.secretEnvironmentKeys["APP_VAULT"] {
        t.Fatalf("expected the parameter marked by its name and the key feeding it carrying the mark")
    }
}

func TestConfiguration_MarkPublic_RebuildKeepsEverySeed(t *testing.T) {
    configuration := newSecretNameConfiguration(
        t,
        map[string]string{"BILLING_API_TOKEN": "t", "MELODY_UNDECLARED_THING": "u"},
        []configcontract.EnvironmentKey{applicationKey("APP_WEBHOOK_TOKEN", "app.webhook_signature", "unset")},
        nil,
    )
    configuration.RegisterRuntime("billing.authorization", "Bearer %env(BILLING_API_TOKEN)%")
    configuration.RegisterRuntime("app.thing", "%env(MELODY_UNDECLARED_THING)%")
    configuration.RegisterRuntime("app.seed", "x")
    configuration.RegisterRuntime("app.seed_reader", "%app.seed%")
    configuration.MarkSecret("app.seed")
    configuration.RegisterRuntime("app.title", "shop")
    mustResolve(t, configuration)

    configuration.MarkPublic("app.title")

    for _, name := range []string{"billing.authorization", "app.thing", "app.seed", "app.seed_reader", "app.webhook_signature"} {
        if false == configuration.MustGet(name).IsSecret() {
            t.Errorf("expected %s still marked after a rebuild", name)
        }
    }

    for _, key := range []string{"BILLING_API_TOKEN", "MELODY_UNDECLARED_THING", "APP_WEBHOOK_TOKEN"} {
        if false == configuration.secretEnvironmentKeys[key] {
            t.Errorf("expected the key %s still marked after a rebuild", key)
        }
    }
}

func TestDefaultSecretNamePatterns_MarkTheShortPasswordAndPrivateKeySpellings(t *testing.T) {
    compiled, compileErr := compileSecretNamePatterns(nil, "field")
    if nil != compileErr {
        t.Fatalf("unexpected refusal: %v", compileErr)
    }

    patterns := func(name string) bool {
        for _, pattern := range compiled {
            if true == pattern.matches(name) {
                return true
            }
        }

        return false
    }

    for _, name := range []string{"DB_PASS", "SMTP_PWD", "MYSQL_PASSWD", "APP_PRIVATEKEY", "app.mail.pass", "JWT_KEYS", "API_KEYS", "ENCRYPTION_KEYS", "ENCRYPTION_KEYS_OLD", "APIKEYS", "PGPASSWORD"} {
        if false == patterns(name) {
            t.Fatalf("expected %s marked secret by the default patterns", name)
        }
    }

    for _, name := range []string{"APP_BYPASS_CACHE", "APP_PASSAGE", "WORKING_DIRECTORY"} {
        if true == patterns(name) {
            t.Fatalf("expected %s left unmarked", name)
        }
    }
}

func TestConfiguration_ARuntimeSecretRefusedAfterBootLeavesNoMarkOnTheNameRegisteredAgain(t *testing.T) {
    configuration := newSecretNameConfiguration(t, map[string]string{}, nil, nil)
    mustResolve(t, configuration)

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected the unresolvable runtime secret refused")
            }
        }()

        configuration.RegisterRuntimeSecret("app.label", "%app.missing%")
    }()

    configuration.RegisterRuntime("app.label", "plain")
    configuration.RegisterRuntime("app.other", "plain")
    configuration.MarkPublic("app.other")

    if true == configuration.MustGet("app.label").IsSecret() {
        t.Fatalf("expected the name registered again in clear")
    }
}

func TestConfiguration_AParameterReadingTheFrameworkSecretIsMarkedWithThePatternsOff(t *testing.T) {
    for _, patterns := range [][]string{{}, {"*_UNRELATED"}} {
        configuration := newSecretNameConfiguration(t, map[string]string{"MELODY_SECRET": strings.Repeat("s", 32)}, nil, patterns)
        configuration.RegisterRuntime("app.signature_seed", "seed %env(MELODY_SECRET)%")
        mustResolve(t, configuration)

        if false == configuration.MustGet("app.signature_seed").IsSecret() {
            t.Fatalf("patterns %v: expected a parameter reading the framework secret marked by the key's own flag", patterns)
        }
    }
}

func TestConfiguration_AnOverriddenFrameworkSecretStaysMarkedWithThePatternsOff(t *testing.T) {
    configuration := newSecretNameConfigurationFrom(t, map[string]string{"MELODY_SECRET": strings.Repeat("s", 32)}, ConfigurationConfig{
        SecretNamePatterns: []string{},
        ParameterOverrides: map[string]string{KernelSecret: strings.Repeat("o", 32)},
    })
    configuration.RegisterRuntime("app.secret_reader", "%kernel.secret%")
    mustResolve(t, configuration)

    if false == configuration.MustGet(KernelSecret).IsSecret() || false == configuration.MustGet("app.secret_reader").IsSecret() {
        t.Fatalf("expected an overridden kernel.secret and its reader marked by the framework table's flag")
    }
}
