package main

import (
    "encoding/json"
    "errors"
    "os/exec"
    "path/filepath"
    "sort"
    "strings"
)

/* processServiceCategory names why a process service may hold state, in the vocabulary CONTAINER.md ("Services are stateless by default") declares. A stateless service holds nothing of a request or a call; the other four hold state for a written reason. */
type processServiceCategory string

const (
    processServiceStateless    processServiceCategory = "stateless"
    processServiceStore        processServiceCategory = "cache, limiter or store — the state is the product, under a lock"
    processServiceConnection   processServiceCategory = "connection or pool holder — a resource the teardown closes"
    processServiceBootRegistry processServiceCategory = "boot registry — written while wiring, frozen once serving"
)

/* processServiceClassification is one row of the inventory: the concrete type the service resolved to when its fields were classified, and the category that classification put it in. The type is part of the row on purpose — a service that changes its type has state nobody measured, and the band says so instead of carrying the old verdict forward. */
type processServiceClassification struct {
    typeName string
    category processServiceCategory
}

/* exampleProcessServiceInventory classifies every process service the composition root registers, by name and resolved type, so a new service is classified by whoever adds it and a stale row is removed. */
var exampleProcessServiceInventory = map[string]processServiceClassification{
    "*github.com/precision-soft/melody/v3/.example/reporting.CatalogReportExporter": {typeName: "*reporting.CatalogReportExporter", category: processServiceStateless},
    "*github.com/precision-soft/melody/v3/.example/reporting.CatalogReportService":  {typeName: "*reporting.CatalogReportService", category: processServiceStateless},
    "*github.com/precision-soft/melody/v3/.example/reporting.ReportFormatter":       {typeName: "*reporting.ReportFormatter", category: processServiceStateless},
    "opentelemetry.otlp.tracer_provider":                                            {typeName: "*otlp.providerHandle", category: processServiceConnection},
    "service-example-archive-database":                                              {typeName: "*bun.DB", category: processServiceConnection},
    "service-example-category-service":                                              {typeName: "*service.CategoryService", category: processServiceStateless},
    "service-example-currency-service":                                              {typeName: "*service.CurrencyService", category: processServiceStateless},
    "service-example-database":                                                      {typeName: "*bun.DB", category: processServiceConnection},
    "service-example-database-registry":                                             {typeName: "*bunorm.ManagerRegistry", category: processServiceConnection},
    "service-example-product-service":                                               {typeName: "*service.ProductService", category: processServiceStateless},
    "service-example-rate-refresh-service":                                          {typeName: "*service.RateRefreshService", category: processServiceStateless},
    "service-example-two-factor-store":                                              {typeName: "*twofactor.Store", category: processServiceStateless},
    "service-example-user-service":                                                  {typeName: "*service.UserService", category: processServiceStateless},
    "service.application.process_role":                                              {typeName: "string", category: processServiceStateless},
    "service.cache":                                                                 {typeName: "*cache.Manager", category: processServiceStateless},
    "service.cache.backend":                                                         {typeName: "*cache.BackendService", category: processServiceStore},
    "service.cache.serializer":                                                      {typeName: "*cache.gobSerializer", category: processServiceStateless},
    "service.clock":                                                                 {typeName: "*clock.SystemClock", category: processServiceStateless},
    "service.config":                                                                {typeName: "*config.Configuration", category: processServiceBootRegistry},
    "service.event.dispatcher":                                                      {typeName: "*event.EventDispatcher", category: processServiceStore},
    "service.example.archive.locker":                                                {typeName: "*pgsql.Locker", category: processServiceStore},
    "service.example.archive.storage":                                               {typeName: "*persistence.ArchiveStorage", category: processServiceStateless},
    "service.example.catalog.journal.repository":                                    {typeName: "*repository.bunCatalogJournalRepository", category: processServiceStateless},
    "service.example.catalog.journal.service":                                       {typeName: "*service.CatalogJournalService", category: processServiceStateless},
    "service.example.catalog.notification.hub":                                      {typeName: "*http.ServerSentEventHub", category: processServiceStore},
    "service.example.catalog.reading.repository":                                    {typeName: "*repository.bunCatalogReadingRepository", category: processServiceStateless},
    "service.example.catalog.storage":                                               {typeName: "*persistence.CatalogStorage", category: processServiceStateless},
    "service.example.category.repository":                                           {typeName: "*repository.bunCategoryRepository", category: processServiceStateless},
    "service.example.currency.repository":                                           {typeName: "*repository.bunCurrencyRepository", category: processServiceStateless},
    "service.example.product.repository":                                            {typeName: "*repository.bunProductRepository", category: processServiceStateless},
    "service.example.rates.http.client":                                             {typeName: "*httpclient.HttpClient", category: processServiceConnection},
    "service.example.report.export.http.client":                                     {typeName: "*httpclient.HttpClient", category: processServiceConnection},
    "service.example.reporting.catalog.journal.source":                              {typeName: "reporting.CatalogJournalSource", category: processServiceStateless},
    "service.example.security.token_namespace":                                      {typeName: "*security.TokenNamespace", category: processServiceStateless},
    "service.example.seeder.category":                                               {typeName: "repository.seederFunc", category: processServiceStateless},
    "service.example.seeder.currency":                                               {typeName: "repository.seederFunc", category: processServiceStateless},
    "service.example.seeder.product":                                                {typeName: "repository.seederFunc", category: processServiceStateless},
    "service.example.seeder.user":                                                   {typeName: "repository.seederFunc", category: processServiceStateless},
    "service.example.user.repository":                                               {typeName: "*repository.bunUserRepository", category: processServiceStateless},
    "service.example.user.session.repository":                                       {typeName: "*repository.bunUserSessionRepository", category: processServiceStateless},
    "service.http.route.registry":                                                   {typeName: "*http.RouteRegistry", category: processServiceBootRegistry},
    "service.http.router":                                                           {typeName: "*http.Router", category: processServiceBootRegistry},
    "service.http.url.generator":                                                    {typeName: "*http.UrlGenerator", category: processServiceStateless},
    "service.lock.locker":                                                           {typeName: "*rueidis.Locker", category: processServiceStore},
    "service.logger":                                                                {typeName: "*logging.jsonLogger", category: processServiceConnection},
    "service.mailer.mailer":                                                         {typeName: "*mailer.Manager", category: processServiceStateless},
    "service.messagebus.bus":                                                        {typeName: "*messagebus.Manager", category: processServiceStateless},
    "service.messagebus.consume_bus":                                                {typeName: "*messagebus.Manager", category: processServiceStateless},
    "service.messagebus.transports":                                                 {typeName: "map[string]contract.Transport", category: processServiceConnection},
    "service.messagebus.transports_closer":                                          {typeName: "*messagebus.TransportsCloser", category: processServiceStateless},
    "service.openapi.info":                                                          {typeName: "openapi.Info", category: processServiceStateless},
    "service.openapi.registry":                                                      {typeName: "*openapi.Registry", category: processServiceBootRegistry},
    "service.outbox.relay":                                                          {typeName: "*outbox.Relay", category: processServiceStateless},
    "service.outbox.store":                                                          {typeName: "*outbox.Store", category: processServiceStateless},
    "service.outbox.transport":                                                      {typeName: "*amqp.Transport", category: processServiceConnection},
    "service.rueidis.client":                                                        {typeName: "*rueidis.singleClient", category: processServiceConnection},
    "service.rueidis.connection":                                                    {typeName: "*rueidis.Connection", category: processServiceConnection},
    "service.rueidis.token_store":                                                   {typeName: "*rueidis.RedisTokenStore", category: processServiceStore},
    "service.security.firewall_manager":                                             {typeName: "*security.FirewallManager", category: processServiceStateless},
    "service.serializer":                                                            {typeName: "*serializer.JsonSerializer", category: processServiceStateless},
    "service.serializer.manager":                                                    {typeName: "*serializer.SerializerManager", category: processServiceStateless},
    "service.session.manager":                                                       {typeName: "*session.Manager", category: processServiceStore},
    "service.session.storage":                                                       {typeName: "*session.FileStorage", category: processServiceStore},
    "service.storage.storage":                                                       {typeName: "*awss3.Storage", category: processServiceConnection},
    "service.translation.translator":                                                {typeName: "*translation.Manager", category: processServiceStateless},
    "service.validator":                                                             {typeName: "*validation.Validator", category: processServiceStore},
}

type exampleContainerDescription struct {
    Name     string `json:"name"`
    Lifetime string `json:"lifetime"`
    IsBuilt  bool   `json:"isBuilt"`
    TypeName string `json:"typeName"`
}

/* exampleProcessServiceInventoryOf answers the inventory one major's example is held to: the rows name their module path, and the fourth major adds the cipher of its integration module, the internal-auth signer, whose judged key id is kept under its lock, the catalogue schema it builds at boot, the prometheus registry the metrics module tears down, its four redis limiters and nonce guards the catalogue's and the currencies' cache namespaces, the two layout-free stores, the welcome delivery repository and the token store under its fourth-major name */
func exampleProcessServiceInventoryOf(major exampleMajor) map[string]processServiceClassification {
    inventory := make(map[string]processServiceClassification, len(exampleProcessServiceInventory)+1)
    for serviceName, classification := range exampleProcessServiceInventory {
        inventory[exampleServiceNameOf(major, strings.Replace(serviceName, "/melody/v3/", "/melody/"+major.label+"/", 1))] = classification
    }

    if 4 == major.number {
        inventory["service.encrypt.cipher"] = processServiceClassification{typeName: "*encrypt.aes256Cipher", category: processServiceStore}
        inventory["service.example.internal_auth_signer"] = processServiceClassification{typeName: "*security.HmacEnvelopeSigner", category: processServiceStore}
        inventory["service.example.catalog_schema"] = processServiceClassification{typeName: "*persistence.CatalogSchema", category: processServiceStateless}
        inventory["service.opentelemetry.prometheus_metrics"] = processServiceClassification{typeName: "*opentelemetry.PrometheusMetrics", category: processServiceStore}
        inventory["service.example.redis.catalog_write_limiter"] = processServiceClassification{typeName: "*rueidis.RateLimiter", category: processServiceStore}
        inventory["service.example.redis.second_factor_budget_limiter"] = processServiceClassification{typeName: "*rueidis.RateLimiter", category: processServiceStore}
        inventory["service.example.redis.account_sign_in_budget_limiter"] = processServiceClassification{typeName: "*rueidis.RateLimiter", category: processServiceStore}
        inventory["service.example.redis.second_factor_replay_guard"] = processServiceClassification{typeName: "*rueidis.NonceGuard", category: processServiceStore}
        inventory["service.example.redis.internal_nonce_guard"] = processServiceClassification{typeName: "*rueidis.NonceGuard", category: processServiceStore}
        inventory["service.amqp.connection"] = processServiceClassification{typeName: "*amqp.Connection", category: processServiceConnection}
        inventory["service.session.storage"] = processServiceClassification{typeName: "*rueidis.SessionStorage", category: processServiceStore}
        inventory["service.rueidis.token_store"] = processServiceClassification{typeName: "*rueidis.TokenStore", category: processServiceStore}
        inventory["service.example.cache.catalogue"] = processServiceClassification{typeName: "*cache.Manager", category: processServiceStateless}
        inventory["service.example.cache.currency"] = processServiceClassification{typeName: "*cache.Manager", category: processServiceStateless}
        inventory["service.example.cache.welcome_email"] = processServiceClassification{typeName: "*cache.Manager", category: processServiceStateless}
        inventory["service.example.cache.product_view"] = processServiceClassification{typeName: "*cache.Manager", category: processServiceStateless}
        inventory["service.example.welcome_email_delivery_repository"] = processServiceClassification{typeName: "*repository.bunWelcomeEmailDeliveryRepository", category: processServiceStateless}
        inventory["service.outbox.transport"] = processServiceClassification{typeName: "*config.outboxRoutingTransport", category: processServiceConnection}
        inventory[exampleServiceNameOf(major, "opentelemetry.otlp.tracer_provider")] = processServiceClassification{typeName: "*otlp.TracerProviderHandle", category: processServiceConnection}

        /* the fourth major's collaborators take the connection, which holds the client, so no client is registered */
        delete(inventory, "service.rueidis.client")

        /* the fourth major's framework session storage caps the sessions per account */
        delete(inventory, "service.example.user_session_repository")
    }

    return inventory
}

/* fourthMajorServiceNameByThirdMajorName re-spells a row the third major's names for the fourth, whose service names follow one grammar, service.<module>.<snake_case_name> */
var fourthMajorServiceNameByThirdMajorName = map[string]string{
    "opentelemetry.otlp.tracer_provider":                "service.opentelemetry.otlp.tracer_provider",
    "service-example-archive-database":                  "service.example.archive_database",
    "service-example-category-service":                  "service.example.category_service",
    "service-example-currency-service":                  "service.example.currency_service",
    "service-example-database":                          "service.example.database",
    "service-example-database-registry":                 "service.example.database_registry",
    "service-example-product-service":                   "service.example.product_service",
    "service-example-rate-refresh-service":              "service.example.rate_refresh_service",
    "service-example-two-factor-store":                  "service.example.two_factor_store",
    "service-example-user-service":                      "service.example.user_service",
    "service.example.archive.locker":                    "service.example.archive_locker",
    "service.example.archive.storage":                   "service.example.archive_storage",
    "service.example.catalog.schema":                    "service.example.catalog_schema",
    "service.example.catalog.journal.repository":        "service.example.catalog_journal_repository",
    "service.example.catalog.journal.service":           "service.example.catalog_journal_service",
    "service.example.catalog.notification.hub":          "service.example.catalog_notification_hub",
    "service.example.catalog.reading.repository":        "service.example.catalog_reading_repository",
    "service.example.catalog.storage":                   "service.example.catalog_storage",
    "service.example.category.repository":               "service.example.category_repository",
    "service.example.currency.repository":               "service.example.currency_repository",
    "service.example.internal_auth.signer":              "service.example.internal_auth_signer",
    "service.example.product.repository":                "service.example.product_repository",
    "service.example.rates.http.client":                 "service.example.rates_http_client",
    "service.example.report.export.http.client":         "service.example.report_export_http_client",
    "service.example.reporting.catalog.journal.source":  "service.example.reporting_catalog_journal_source",
    "service.example.security.token_namespace":          "service.example.security_token_namespace",
    "service.example.seeder.category":                   "service.example.seeder_category",
    "service.example.seeder.currency":                   "service.example.seeder_currency",
    "service.example.seeder.product":                    "service.example.seeder_product",
    "service.example.seeder.user":                       "service.example.seeder_user",
    "service.example.user.repository":                   "service.example.user_repository",
    "service.example.user.session.repository":           "service.example.user_session_repository",
    "service.http.request.context":                      "service.http.request_context",
    "service.http.route.registry":                       "service.http.route_registry",
    "service.http.url.generator":                        "service.http.url_generator",
}

/* exampleServiceNameOf answers the name one major's example registers a service under */
func exampleServiceNameOf(major exampleMajor, serviceName string) string {
    if 4 <= major.number {
        if renamed, found := fourthMajorServiceNameByThirdMajorName[serviceName]; true == found {
            return renamed
        }
    }

    return serviceName
}

/* exampleBootServiceNameList is the composition root's list of services built at boot rather than at first use (config.ResolveBootServices); the describing listing of a fresh console process, which builds nothing on its own, shows each one built */
var exampleBootServiceNameList = []string{
    "service.example.catalog.notification.hub",
}

type exampleContainerBuildItem struct {
    Name        string `json:"name"`
    TypeName    string `json:"typeName"`
    ErrorString string `json:"error"`
    NotBuilt    string `json:"notBuilt"`
}

/* runExampleCommandTolerantOfExit answers a command's output whatever its exit status, since the third major's debug:container --build exits 1 after writing its document while a scoped service resolves a request-phase service by type; a binary that could not start still fails. */
func runExampleCommandTolerantOfExit(major exampleMajor, workspace string, arguments ...string) string {
    command := exec.Command(filepath.Join(workspace, "application"), arguments...)
    command.Dir = workspace
    command.Env = exampleRunEnvironment()

    output, runErr := command.CombinedOutput()
    plain := exampleStripAnsi(string(output))

    exitErr := (*exec.ExitError)(nil)
    if nil != runErr && false == errors.As(runErr, &exitErr) {
        fail("[%s] %s could not run: %v:\n%s", major.label, strings.Join(arguments, " "), runErr, exampleTail(plain, 20))
    }

    return plain
}

/* assertExampleProcessServicesAreClassified pins the form of the stateless-by-default class on the live composition root: the describing listing names every registration and its lifetime, the building sweep names the concrete type each process service resolves to, and each of them must be a row of the inventory above, with the type the row was measured on. A row that consumes no registration is dead and fails the same way a missing one does — a list of exceptions that tolerates dead entries grows into a list of excuses. */
func assertExampleProcessServicesAreClassified(major exampleMajor, workspace string) {
    describeOutput := runExampleCommand(major, workspace, "debug:container", "--format=json")
    describeEnvelope := struct {
        Data struct {
            Items []exampleContainerDescription `json:"items"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(exampleJsonDocument(describeOutput)), &describeEnvelope); nil != decodeErr {
        fail("[%s] debug:container --format=json emitted no decodable envelope (%v):\n%s", major.label, decodeErr, exampleTail(describeOutput, 20))
    }

    builtByName := map[string]bool{}
    for _, description := range describeEnvelope.Data.Items {
        builtByName[description.Name] = description.IsBuilt
    }
    for _, thirdMajorServiceName := range exampleBootServiceNameList {
        serviceName := exampleServiceNameOf(major, thirdMajorServiceName)
        if false == builtByName[serviceName] {
            fail("[%s] %s is not built at boot: the composition root resolves it before the first request, so its provider installs what it needs before a reader could reach it", major.label, serviceName)
        }
    }
    pass("[%s] the %d service(s) the composition root builds at boot are built before the first request", major.label, len(exampleBootServiceNameList))

    /* the fourth major judges a request-phase type at boot against its phase, so its sweep exits 0 */
    buildOutput := ""
    if 4 <= major.number {
        buildOutput = runExampleCommand(major, workspace, "debug:container", "--build", "--format=json")
    } else {
        buildOutput = runExampleCommandTolerantOfExit(major, workspace, "debug:container", "--build", "--format=json")
    }
    buildEnvelope := struct {
        Data struct {
            Items []exampleContainerBuildItem `json:"items"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(exampleJsonDocument(buildOutput)), &buildEnvelope); nil != decodeErr {
        fail("[%s] debug:container --build --format=json emitted no decodable envelope (%v):\n%s", major.label, decodeErr, exampleTail(buildOutput, 20))
    }

    concreteTypeByName := map[string]string{}
    for _, item := range buildEnvelope.Data.Items {
        concreteTypeByName[item.Name] = item.TypeName
    }

    /* an exit of 0 is only as good as the rows behind it: the scoped request trail is listed as not built for a request, and nothing failed */
    if 4 <= major.number {
        requestTrailRows := 0
        for _, item := range buildEnvelope.Data.Items {
            if "" != item.ErrorString {
                fail("[%s] debug:container --build reported %s as failed: %s", major.label, item.Name, item.ErrorString)
            }

            if true == strings.HasSuffix(item.Name, "reporting-request-trail") {
                requestTrailRows++
                if "not built: needs a request" != item.NotBuilt {
                    fail("[%s] debug:container --build listed %s as %q, not as needing a request", major.label, item.Name, item.NotBuilt)
                }
            }
        }

        if 1 != requestTrailRows {
            fail("[%s] debug:container --build listed the scoped request trail %d time(s)", major.label, requestTrailRows)
        }

        pass("[%s] debug:container --build lists the scoped request trail as needing a request and fails no service", major.label)
    }

    problems, processServices, scopedServices := exampleProcessServiceProblems(describeEnvelope.Data.Items, concreteTypeByName, exampleProcessServiceInventoryOf(major))

    if 0 == processServices {
        fail("[%s] debug:container listed no process service, so the inventory pin below would be vacuous:\n%s", major.label, exampleTail(describeOutput, 20))
    }

    if 0 < len(problems) {
        fail("[%s] the process-service inventory does not match the composition root (%d problem(s)):\n  %s", major.label, len(problems), strings.Join(problems, "\n  "))
    }

    pass("[%s] every one of the %d process services is classified by name and resolved type (%d scoped, %d rows)", major.label, processServices, scopedServices, len(exampleProcessServiceInventory))
}

/* exampleProcessServiceProblems compares what the composition root registered with the inventory: a process service without a row, a row whose measured type is not the one the service resolves to, and a row no registration consumes are each a problem, named. Scoped services are counted and left alone — their state is the request's by construction. The problems come back sorted, so a failure reads the same on every run. */
func exampleProcessServiceProblems(
    descriptions []exampleContainerDescription,
    concreteTypeByName map[string]string,
    inventory map[string]processServiceClassification,
) ([]string, int, int) {
    processServices := 0
    scopedServices := 0
    consumed := map[string]struct{}{}
    problems := []string{}

    for _, description := range descriptions {
        if "scoped" == description.Lifetime {
            scopedServices++

            continue
        }
        processServices++

        classification, isClassified := inventory[description.Name]
        if false == isClassified {
            problems = append(problems, description.Name+": not classified — a process service holds no request state, or says why on its type; add its row")

            continue
        }
        consumed[description.Name] = struct{}{}

        concreteType, wasBuilt := concreteTypeByName[description.Name]
        if false == wasBuilt || "" == concreteType {
            problems = append(problems, description.Name+": the build sweep resolved no type for it")

            continue
        }
        if classification.typeName != concreteType {
            problems = append(problems, description.Name+": resolves to "+concreteType+" where its state was measured on "+classification.typeName+" — re-measure and update the row")
        }
    }

    for name := range inventory {
        if _, isLive := consumed[name]; false == isLive {
            problems = append(problems, name+": classified but not registered — a dead row is removed, not kept")
        }
    }

    sort.Strings(problems)

    return problems, processServices, scopedServices
}
