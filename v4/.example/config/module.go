package config

import (
    "context"
    "sync"
    "sync/atomic"

    amqp "github.com/precision-soft/melody/integrations/amqp/v4"
    melodyawss3 "github.com/precision-soft/melody/integrations/aws/s3/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyencrypt "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    melodyopentelemetry "github.com/precision-soft/melody/integrations/opentelemetry/v4"
    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    handlerevent "github.com/precision-soft/melody/v4/.example/handler/event"
    "github.com/precision-soft/melody/v4/.example/security"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodymailercontract "github.com/precision-soft/melody/v4/mailer/contract"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    melodyopenapi "github.com/precision-soft/melody/v4/openapi"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    melodytranslationcontract "github.com/precision-soft/melody/v4/translation/contract"
)

type Module struct {
    configuration      melodyconfigcontract.Configuration
    applicationVersion string

    messageBusDispatch  melodymessagebuscontract.Bus
    messageBusConsume   melodymessagebuscontract.Bus
    messageBusTransport melodymessagebuscontract.Transport

    jwtKeys              []melodysecuritycontract.JwtKey
    jwtCurrentKeyId      string
    tokenValidator       melodysecuritycontract.TokenValidator
    opaqueTokenStore     *melodysecurity.InMemoryTokenStore
    opaqueTokenValidator melodysecuritycontract.TokenValidator

    hmacSecrets             melodysecurity.HmacSecretProvider
    hmacApplications        melodysecurity.HmacApplicationRegistry
    internalAuthApplication string

    impersonatedUsers melodysecuritycontract.ImpersonatedUserResolver

    translator melodytranslationcontract.Translator

    /* the http shutdown hook is handed no runtime, so the provider leaves the hub here */
    builtServerSentEventHub atomic.Pointer[melodyhttp.ServerSentEventHub]
    eventStreamSlots        *handlerevent.StreamSlots

    openApiRegistry *melodyopenapi.Registry

    mailer melodymailercontract.Mailer

    metricsMiddleware melodyhttpcontract.Middleware
    prometheusMetrics *melodyopentelemetry.PrometheusMetrics

    metricsToken string

    lifecycleDecorator melodyapplicationcontract.HttpHandlerDecorator

    redisProvider   *melodyrueidis.Provider
    redisParameters melodyrueidis.ConnectionParameters

    amqpProviderOnce  sync.Once
    amqpProviderBuilt *amqp.Provider

    catalogWriteThrottle melodyhttpcontract.Middleware

    loginDoorAuthenticator security.LoginDoorAuthenticator
    loginDoorLimiter       lateBoundRateLimiter

    storageClient *melodyawss3.Client
    storageBucket string

    databaseDefinitions []melodybunorm.ProviderDefinition
    catalogueWired      bool

    processContext context.Context

    trustedProxyResolver *trustedProxyResolver

    /* kept as an answer: asking the registry would open the connection to find out */
    archiveWired bool

    catalogLocation string
    archiveLocation string
    cipher          melodyencrypt.Cipher
}

func NewExampleModule(ctx context.Context, configuration melodyconfigcontract.Configuration) *Module {
    moduleInstance := &Module{
        processContext:   ctx,
        configuration:    configuration,
        eventStreamSlots: handlerevent.NewStreamSlots(handlerevent.StreamCapPerUser),
    }
    moduleInstance.buildTrustedProxyResolver()
    moduleInstance.buildObservability()
    moduleInstance.buildEncrypt()
    moduleInstance.buildRedis()
    moduleInstance.buildStorage()
    moduleInstance.buildDatabase()
    moduleInstance.buildMessageBus()
    moduleInstance.buildTokenAuth()
    moduleInstance.buildInternalAuth()
    moduleInstance.buildMetricsAuth()
    moduleInstance.buildImpersonation()
    moduleInstance.buildTranslation()
    moduleInstance.buildOpenApi()
    moduleInstance.buildMailer()

    return moduleInstance
}

const (
    environmentKeyMysqlHost     = "MYSQL_HOST"
    environmentKeyMysqlPort     = "MYSQL_PORT"
    environmentKeyMysqlDatabase = "MYSQL_DATABASE"
    environmentKeyMysqlUser     = "MYSQL_USER"
    environmentKeyMysqlPassword = "MYSQL_PASSWORD"
    environmentKeyMysqlInsecure = "MYSQL_INSECURE"

    environmentKeyPgsqlHost     = "PGSQL_HOST"
    environmentKeyPgsqlPort     = "PGSQL_PORT"
    environmentKeyPgsqlDatabase = "PGSQL_DATABASE"
    environmentKeyPgsqlUser     = "PGSQL_USER"
    environmentKeyPgsqlPassword = "PGSQL_PASSWORD"
    environmentKeyPgsqlInsecure = "PGSQL_INSECURE"

    environmentKeyRedisAddress      = "REDIS_ADDRESS"
    environmentKeyRedisUser         = "REDIS_USER"
    environmentKeyRedisPassword     = "REDIS_PASSWORD"
    environmentKeySessionFile       = "APP_SESSION_FILE"
    environmentKeySessionStorage    = "APP_SESSION_STORAGE"
    environmentKeyMetricsToken      = "APP_METRICS_TOKEN"
    environmentKeyEncryptKeys       = "APP_ENCRYPT_KEYS"
    environmentKeyEncryptCurrentKey = "APP_ENCRYPT_CURRENT_KEY"

    environmentKeyAmqpDsn = "AMQP_DSN"

    environmentKeyS3Endpoint  = "S3_ENDPOINT"
    environmentKeyS3AccessKey = "S3_ACCESS_KEY"
    environmentKeyS3SecretKey = "S3_SECRET_KEY"
    environmentKeyS3Insecure  = "S3_INSECURE"
    environmentKeyS3Region    = "S3_REGION"
    environmentKeyS3Bucket    = "S3_BUCKET"

    environmentKeySmtpAddress        = "SMTP_ADDRESS"
    environmentKeySmtpUsername       = "SMTP_USERNAME"
    environmentKeySmtpPassword       = "SMTP_PASSWORD"
    environmentKeySmtpAllowPlaintext = "SMTP_ALLOW_PLAINTEXT"
    environmentKeySmtpImplicitTls    = "SMTP_IMPLICIT_TLS"

    environmentKeyDeviceIdentifierMaxBytes = "APP_DEVICE_IDENTIFIER_MAX_BYTES"

    environmentKeyLocalStorageDirectory = "APP_LOCAL_STORAGE_DIRECTORY"

    environmentKeyOtelExporterEndpoint = "OTEL_EXPORTER_OTLP_ENDPOINT"
    environmentKeyOtelExporterInsecure = "OTEL_EXPORTER_OTLP_INSECURE"

    environmentKeyCorsAllowOrigins     = "APP_CORS_ALLOW_ORIGINS"
    environmentKeyRequestBudgetPerHour = "APP_REQUEST_BUDGET_PER_HOUR"
    environmentKeyTrustedProxyList     = "APP_TRUSTED_PROXY_LIST"
    environmentKeyRatesBaseUrl         = "RATES_BASE_URL"
    environmentKeyRatesApiKey          = "RATES_API_KEY"
    environmentKeyRatesBaseCurrency    = "RATES_BASE_CURRENCY"
    environmentKeyReportExportEndpoint = "APP_REPORTING_EXPORT_ENDPOINT"
)

func (instance *Module) Name() string {
    return "example"
}

func (instance *Module) Description() string {
    return "melody product catalog example application"
}

var _ melodyapplicationcontract.Module = (*Module)(nil)
