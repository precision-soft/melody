package main

import (
    "context"
    "encoding/json"
    "fmt"
    "net/http"
    "time"

    "github.com/uptrace/bun"
)

/* the nomenclature's writes sit behind ROLE_EDITOR, which the section's own client does not hold */
const (
    exampleEditorUsername = "editor"
    exampleEditorPassword = "editor"
)

const (
    exampleProductListRoute   = "/products/api/read/"
    exampleProductCreateRoute = "/products/api/create/"
    exampleCatalogReportRoute = "/catalog/report/"

    exampleProductListCacheKey = "example-product-list"

    /* the write budget config/redis.go declares */
    exampleWriteAllowance = 30
)

type exampleEnvelope struct {
    Success bool            `json:"success"`
    Payload json.RawMessage `json:"payload"`
}

type exampleProduct struct {
    Id    string  `json:"id"`
    Name  string  `json:"name"`
    Price float64 `json:"price"`
    Stock int64   `json:"stock"`
}

type exampleJournalEntry struct {
    Id        int64  `json:"id"`
    Actor     string `json:"actor"`
    Action    string `json:"action"`
    Subject   string `json:"subject"`
    SubjectId string `json:"subjectId"`
}

type exampleCatalogReport struct {
    RecordedAt string                `json:"recordedAt"`
    Payload    string                `json:"payload"`
    FromCache  bool                  `json:"fromCache"`
    Journal    []exampleJournalEntry `json:"journal"`
}

/* carries the major because the three examples share one redis and one mysql in development */
func exampleCachePrefix(major exampleMajor) string {
    return "melody-example-" + major.label + ":cache:"
}

func exampleMajorRateLimitPrefix(major exampleMajor) string {
    return exampleRateLimitPrefixOf(major.label, major.number)
}

/* the fourth major's limiter counts in a hash under rate_limiter:, the earlier majors' string counters under rate_limit: */
func exampleRateLimitPrefixOf(label string, majorNumber int) string {
    if 4 <= majorNumber {
        return "melody-example-" + label + ":rate_limiter:"
    }

    return "melody-example-" + label + ":rate_limit:"
}

func exampleProductTable(major exampleMajor) string {
    return "melody_example_" + major.label + "_product"
}

func exampleJournalTable(major exampleMajor) string {
    return "melody_example_" + major.label + "_catalog_journal"
}

/* the v1 example keeps its journal on postgres beside a mysql catalogue */
func exampleJournalDsn(major exampleMajor, mysqlDsn string, postgresDsn string) (string, string) {
    if true == major.journalOnPostgres {
        /* the journal lives in melody_example_v<major>, not in the database POSTGRES_DSN names */
        return examplePostgresDsn(major, postgresDsn), "POSTGRES_DSN"
    }

    return mysqlDsn, "MYSQL_DSN"
}

func openExampleJournal(major exampleMajor, journalDsn string) *bun.DB {
    if true == major.journalOnPostgres {
        return openPostgres(journalDsn)
    }

    return openMysql(major.label, journalDsn)
}

/* a decode straight into the payload type would yield a zero value past the presenter's envelope */
func decodeExampleData(label string, route string, body string, target any) {
    envelope := exampleEnvelope{}

    decodeErr := json.Unmarshal([]byte(body), &envelope)
    if nil != decodeErr {
        fail("[%s] %s: the response is not the api envelope (%v): %s", label, route, decodeErr, body)
    }

    if false == envelope.Success {
        fail("[%s] %s: the api envelope reports a failure: %s", label, route, body)
    }

    if 0 == len(envelope.Payload) {
        fail("[%s] %s: the api envelope carried no payload: %s", label, route, body)
    }

    decodeErr = json.Unmarshal(envelope.Payload, target)
    if nil != decodeErr {
        fail("[%s] %s: the payload does not decode (%v): %s", label, route, decodeErr, body)
    }
}

/* every check is made through the application and out of band, since one code path writing and reading would cancel a defect out */
func runExampleIntegrationAssertions(
    major exampleMajor,
    client *exampleClient,
    application *exampleApplication,
    redisAddress string,
    mysqlDsn string,
    postgresDsn string,
) {
    editor := exampleEditorClient(major, application)

    assertExampleCatalogReport(major, client)
    createdProductId := assertExampleProductPersisted(major, editor, application, mysqlDsn)
    assertExampleListingCached(major, editor, application, redisAddress, mysqlDsn, postgresDsn)
    assertExampleJournalRecordedTheWrite(major, editor, createdProductId, mysqlDsn, postgresDsn)
    assertExampleWritesAreRateLimited(major, editor, redisAddress)

    removeExampleProbeRows(major, createdProductId, mysqlDsn, postgresDsn)
}

func exampleEditorClient(major exampleMajor, application *exampleApplication) *exampleClient {
    editor := newExampleClient(major)

    response := editor.call(
        "POST",
        exampleSignInRoute(major),
        "application/json",
        "application/json",
        exampleCredentialBody(exampleEditorUsername, exampleEditorPassword),
    )
    if http.StatusOK != response.statusCode {
        fail(
            "[%s] the seeded editor could not sign in (%d), so the nomenclature's writes cannot be driven:\n%s\n%s",
            major.label, response.statusCode, response.body, application.logTail(20),
        )
    }

    return editor
}

func assertExampleCatalogReport(major exampleMajor, client *exampleClient) {
    response := client.call("GET", exampleCatalogReportRoute, "application/json", "", "")
    if http.StatusOK != response.statusCode {
        fail("[%s] %s: expected 200, got %d: %s", major.label, exampleCatalogReportRoute, response.statusCode, response.body)
    }

    report := exampleCatalogReport{}
    decodeExampleData(major.label, exampleCatalogReportRoute, response.body, &report)

    if "" == report.RecordedAt {
        fail("[%s] %s: the report carried no clock stamp: %s", major.label, exampleCatalogReportRoute, response.body)
    }

    if _, parseErr := time.Parse(time.RFC3339, report.RecordedAt); nil != parseErr {
        fail("[%s] %s: the clock stamp is not a timestamp (%v): %q", major.label, exampleCatalogReportRoute, parseErr, report.RecordedAt)
    }

    /* a report that stopped reading would say products=0 */
    if false == exampleReportCountsAtLeast(report.Payload, "products=", 1) {
        fail("[%s] %s: the reading reports an empty catalogue: %q", major.label, exampleCatalogReportRoute, report.Payload)
    }

    pass("[%s] the clock-stamped catalogue reading answered with %q and counted the seeded catalogue", major.label, report.RecordedAt)
}

func exampleReportCountsAtLeast(payload string, field string, wanted int) bool {
    value := 0

    _, scanErr := fmt.Sscanf(exampleReportField(payload, field), "%d", &value)
    if nil != scanErr {
        return false
    }

    return wanted <= value
}

func exampleReportField(payload string, field string) string {
    for _, part := range splitExampleReportFields(payload) {
        if len(part) > len(field) && part[:len(field)] == field {
            return part[len(field):]
        }
    }

    return ""
}

func splitExampleReportFields(payload string) []string {
    parts := make([]string, 0, 3)
    current := ""

    for _, character := range payload {
        if ' ' == character {
            parts = append(parts, current)
            current = ""

            continue
        }

        current = current + string(character)
    }

    return append(parts, current)
}

/* without a database the example keeps the catalogue in memory, leaving nothing to read out of band */
func assertExampleProductPersisted(
    major exampleMajor,
    editor *exampleClient,
    application *exampleApplication,
    mysqlDsn string,
) string {
    body := `{"name":"e2e catalogue probe","description":"probe","categoryId":"cat-1","price":42.5,"currencyId":"cur-eur","stock":7}`

    response := editor.call("POST", exampleProductCreateRoute, "application/json", "application/json", body)
    if http.StatusOK != response.statusCode && http.StatusCreated != response.statusCode {
        fail(
            "[%s] %s: expected the write to be accepted, got %d: %s\n%s",
            major.label, exampleProductCreateRoute, response.statusCode, response.body, application.logTail(20),
        )
    }

    created := exampleProduct{}
    decodeExampleData(major.label, exampleProductCreateRoute, response.body, &created)

    if "" == created.Id {
        fail("[%s] %s: the write reported no identifier: %s", major.label, exampleProductCreateRoute, response.body)
    }

    if "" == mysqlDsn {
        skip(
            "[%s] product %q was not re-read out of band: MYSQL_DSN is cleared, so the catalogue is the in-memory one",
            major.label, created.Id,
        )

        return created.Id
    }

    database := openMysql(major.label, mysqlDsn)
    defer func() {
        _ = database.Close()
    }()

    row := struct {
        Name  string  `bun:"name"`
        Price float64 `bun:"price"`
        Stock int64   `bun:"stock"`
    }{}

    scanErr := database.
        NewSelect().
        Table(exampleProductTable(major)).
        Column("name", "price", "stock").
        Where("id = ?", created.Id).
        Limit(1).
        Scan(context.Background(), &row)
    if nil != scanErr {
        fail(
            "[%s] product %q is not in %s out of band (%v) — the api accepted a write that reached no database",
            major.label, created.Id, exampleProductTable(major), scanErr,
        )
    }

    if created.Name != row.Name || created.Price != row.Price || created.Stock != row.Stock {
        fail(
            "[%s] %s holds %q/%v/%d where the api reported %q/%v/%d",
            major.label, exampleProductTable(major), row.Name, row.Price, row.Stock, created.Name, created.Price, created.Stock,
        )
    }

    pass("[%s] the created product %q is in %s out of band, field for field", major.label, created.Id, exampleProductTable(major))

    return created.Id
}

func assertExampleListingCached(
    major exampleMajor,
    editor *exampleClient,
    application *exampleApplication,
    redisAddress string,
    mysqlDsn string,
    postgresDsn string,
) {
    if "" == redisAddress {
        skip("[%s] the listing cache was not verified: REDIS_ADDRESS is cleared, so the key cannot be read out of band", major.label)

        return
    }

    redisClient := openRedis(redisAddress)
    defer redisClient.Close()

    storedKey := exampleCachePrefix(major) + exampleProductListCacheKey

    _, _ = redisClient.Do(
        context.Background(),
        redisClient.B().Del().Key(storedKey).Build(),
    ).AsInt64()

    listing := editor.call("GET", exampleProductListRoute, "application/json", "", "")
    if http.StatusOK != listing.statusCode {
        fail(
            "[%s] %s: expected 200, got %d: %s\n%s",
            major.label, exampleProductListRoute, listing.statusCode, listing.body, application.logTail(20),
        )
    }

    warm, existsErr := redisClient.Do(
        context.Background(),
        redisClient.B().Exists().Key(storedKey).Build(),
    ).AsInt64()
    if nil != existsErr {
        fail("[%s] could not ask redis for %q out of band (%v)", major.label, storedKey, existsErr)
    }

    if 1 != warm {
        fail(
            "[%s] the listing answered but %q is not in redis, so the catalogue is not cached where anything else can see it",
            major.label, storedKey,
        )
    }

    body := `{"name":"e2e cache probe","description":"probe","categoryId":"cat-1","price":1,"currencyId":"cur-eur","stock":1}`

    invalidating := editor.call("POST", exampleProductCreateRoute, "application/json", "application/json", body)
    if http.StatusOK != invalidating.statusCode && http.StatusCreated != invalidating.statusCode {
        fail("[%s] %s: the invalidating write was refused with %d: %s", major.label, exampleProductCreateRoute, invalidating.statusCode, invalidating.body)
    }

    invalidated := exampleProduct{}
    decodeExampleData(major.label, exampleProductCreateRoute, invalidating.body, &invalidated)

    cold, existsErr := redisClient.Do(
        context.Background(),
        redisClient.B().Exists().Key(storedKey).Build(),
    ).AsInt64()
    if nil != existsErr {
        fail("[%s] could not ask redis for %q out of band after the write (%v)", major.label, storedKey, existsErr)
    }

    if 0 != cold {
        fail(
            "[%s] %q survived a write, so the next listing would serve a catalogue that no longer exists",
            major.label, storedKey,
        )
    }

    pass("[%s] the listing was cached under %q and the write dropped it, both read out of band", major.label, storedKey)

    removeExampleProbeRows(major, invalidated.Id, mysqlDsn, postgresDsn)
}

/* the route that created the entry does not expose it, so this read cannot share its code path */
func assertExampleJournalRecordedTheWrite(major exampleMajor, editor *exampleClient, productId string, mysqlDsn string, postgresDsn string) {
    journalDsn, journalDsnVariable := exampleJournalDsn(major, mysqlDsn, postgresDsn)
    if "" == journalDsn {
        skip("[%s] the journal was not read out of band: %s is cleared", major.label, journalDsnVariable)

        return
    }

    database := openExampleJournal(major, journalDsn)
    defer func() {
        _ = database.Close()
    }()

    row := struct {
        Actor   string `bun:"actor"`
        Action  string `bun:"action"`
        Subject string `bun:"subject"`
    }{}

    scanErr := database.
        NewSelect().
        Table(exampleJournalTable(major)).
        Column("actor", "action", "subject").
        Where("subject_id = ?", productId).
        Where("action = ?", "created").
        Limit(1).
        Scan(context.Background(), &row)
    if nil != scanErr {
        fail(
            "[%s] the creation of %q left no entry in %s (%v) — a change to the nomenclature went unrecorded",
            major.label, productId, exampleJournalTable(major), scanErr,
        )
    }

    if "product" != row.Subject {
        fail("[%s] the journal recorded subject %q for a product write", major.label, row.Subject)
    }

    /* the journal records the token's identifier, and the seeded editor is user-2 */
    if "" == row.Actor || "system" == row.Actor {
        fail(
            "[%s] the journal attributed a signed-in editor's write to %q, so the actor was not carried",
            major.label, row.Actor,
        )
    }

    pass("[%s] the journal recorded %s of product %q by %q, read out of band", major.label, row.Action, productId, row.Actor)
}

/* the middleware runs before the handler, so a body that fails validation still spends the allowance */
func assertExampleWritesAreRateLimited(major exampleMajor, editor *exampleClient, redisAddress string) {
    if "" == redisAddress {
        skip("[%s] the write budget was not verified: REDIS_ADDRESS is cleared, so there is no limiter and no counter to reset", major.label)

        return
    }

    /* every major calls from one client address, so the counter is reset per major */
    resetExampleRateLimitCounters(major.label, redisAddress, exampleMajorRateLimitPrefix(major))

    refused := `{"name":""}`

    for attempt := 1; attempt <= exampleWriteAllowance; attempt = attempt + 1 {
        response := editor.call("POST", exampleProductCreateRoute, "application/json", "application/json", refused)
        if http.StatusTooManyRequests == response.statusCode {
            fail(
                "[%s] %s: write %d of %d was refused with 429 before the allowance was spent",
                major.label, exampleProductCreateRoute, attempt, exampleWriteAllowance,
            )
        }
    }

    exhausted := editor.call("POST", exampleProductCreateRoute, "application/json", "application/json", refused)
    if http.StatusTooManyRequests != exhausted.statusCode {
        fail(
            "[%s] %s: expected 429 on write %d, got %d",
            major.label, exampleProductCreateRoute, exampleWriteAllowance+1, exhausted.statusCode,
        )
    }

    reading := editor.call("GET", exampleProductListRoute, "application/json", "", "")
    if http.StatusOK != reading.statusCode {
        fail(
            "[%s] %s: the listing answered %d while the write budget was spent — the limit reached the reads",
            major.label, exampleProductListRoute, reading.statusCode,
        )
    }

    resetExampleRateLimitCounters(major.label, redisAddress, exampleMajorRateLimitPrefix(major))

    pass(
        "[%s] the writes allowed exactly %d and refused the next with 429, while the listing kept answering",
        major.label, exampleWriteAllowance,
    )
}

/* the examples share their development backends, so a probe left behind would be counted by the next run */
func removeExampleProbeRows(major exampleMajor, productId string, mysqlDsn string, postgresDsn string) {
    if "" == productId {
        return
    }

    journalDsn, _ := exampleJournalDsn(major, mysqlDsn, postgresDsn)
    if "" != journalDsn {
        journalDatabase := openExampleJournal(major, journalDsn)

        _, journalErr := journalDatabase.
            NewDelete().
            Table(exampleJournalTable(major)).
            Where("subject_id = ?", productId).
            Exec(context.Background())

        _ = journalDatabase.Close()

        if nil != journalErr {
            fail("[%s] the journal rows this run created could not be removed (%v)", major.label, journalErr)
        }
    }

    if "" == mysqlDsn {
        return
    }

    database := openMysql(major.label, mysqlDsn)
    defer func() {
        _ = database.Close()
    }()

    _, productErr := database.
        NewDelete().
        Table(exampleProductTable(major)).
        Where("id = ?", productId).
        Exec(context.Background())
    if nil != productErr {
        fail("[%s] the product this run created could not be removed (%v)", major.label, productErr)
    }
}
