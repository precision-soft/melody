package reporting

import (
    "context"
    "errors"
    "fmt"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
)

const catalogReadingCacheKey = "catalog.reading"

const catalogReadingMinimumLifetime = time.Hour + 5*time.Minute

func catalogReadingLifetime(refreshInterval time.Duration) time.Duration {
    if catalogReadingMinimumLifetime > refreshInterval {
        return catalogReadingMinimumLifetime
    }

    return refreshInterval
}

const (
    catalogReadingProductCountField = "products="
    catalogReadingJournalCountField = "journal="
)

const catalogReadingRecordedAtField = "recorded_at="

func NewReportFormatter() *ReportFormatter {
    return &ReportFormatter{}
}

type ReportFormatter struct {
}

func (instance *ReportFormatter) Format(title string, count int) string {
    return fmt.Sprintf("%s: %d entries", title, count)
}

//melody:bind refreshInterval=app.reporting.refresh_interval
func NewCatalogReportService(
    formatter *ReportFormatter,
    productService *service.ProductService,
    journalRepository repository.CatalogJournalRepository,
    cacheInstance melodycachecontract.Cache,
    clockInstance melodyclockcontract.Clock,
    catalogTitle string,
    maxItemsPerPage int,
    refreshInterval time.Duration,
) (*CatalogReportService, error) {
    /* a page size below one would answer every listing empty */
    if 1 > maxItemsPerPage {
        return nil, errors.New("app.max_items_per_page must be at least 1, got " + strconv.Itoa(maxItemsPerPage))
    }

    return &CatalogReportService{
        formatter:         formatter,
        productService:    productService,
        journalRepository: journalRepository,
        cache:             cacheInstance,
        clock:             clockInstance,
        catalogTitle:      catalogTitle,
        maxItemsPerPage:   maxItemsPerPage,
        refreshInterval:   refreshInterval,
    }, nil
}

type CatalogReportService struct {
    formatter         *ReportFormatter
    productService    *service.ProductService
    journalRepository repository.CatalogJournalRepository
    cache             melodycachecontract.Cache
    clock             melodyclockcontract.Clock
    catalogTitle      string
    maxItemsPerPage   int
    refreshInterval   time.Duration
}

type CatalogReading struct {
    RecordedAt time.Time
    Headline   string
    Payload    string
    FromCache  bool
}

func (instance *CatalogReportService) Reading(runtimeInstance melodycontainercontract.Runtime) (*CatalogReading, error) {
    /* one round trip: Get answers presence and value together, so no entry can expire between two reads */
    payload, cached, getErr := melodycache.Get[string](melodycache.For(runtimeInstance, instance.cache), catalogReadingCacheKey)
    if nil != getErr && false == melodycache.IsDeserializationError(getErr) {
        return nil, getErr
    }

    if true == cached {
        /* the stamp comes out of the payload, not off the clock, so RecordedAt is the age of the reading */
        recordedAt, readable := recordedAtOf(payload)
        productCount, counted := payloadCountOf(payload, catalogReadingProductCountField)
        if true == readable && true == counted {
            return &CatalogReading{
                RecordedAt: recordedAt,
                Headline:   instance.Headline(productCount),
                Payload:    payload,
                FromCache:  true,
            }, nil
        }
    }

    return instance.Refresh(runtimeInstance)
}

func (instance *CatalogReportService) Refresh(runtimeInstance melodycontainercontract.Runtime) (*CatalogReading, error) {
    recordedAt := instance.clock.Now()

    products, listErr := instance.productService.List(runtimeInstance)
    if nil != listErr {
        return nil, listErr
    }

    journalCount, countErr := instance.journalRepository.Count(runtimeInstance)
    if nil != countErr {
        return nil, countErr
    }

    payload := catalogReadingProductCountField + strconv.Itoa(len(products)) +
        " " + catalogReadingJournalCountField + strconv.Itoa(journalCount) +
        " " + catalogReadingRecordedAtField + recordedAt.UTC().Format(time.RFC3339)

    setErr := melodycache.For(runtimeInstance, instance.cache).Set(catalogReadingCacheKey, payload, melodybound.Of(catalogReadingLifetime(instance.refreshInterval)), melodycachecontract.SetOptions{})
    if nil != setErr {
        return nil, setErr
    }

    return &CatalogReading{
        RecordedAt: recordedAt,
        Headline:   instance.Headline(len(products)),
        Payload:    payload,
        FromCache:  false,
    }, nil
}

func (instance *CatalogReportService) Archive(runtimeInstance melodycontainercontract.Runtime, reading *CatalogReading) (bool, error) {
    if nil == reading {
        return false, fmt.Errorf("reading is required")
    }

    readingRepository, resolveErr := instance.readingRepositoryOf(runtimeInstance)
    if nil != resolveErr {
        return false, resolveErr
    }

    productCount, productCountFound := payloadCountOf(reading.Payload, catalogReadingProductCountField)
    journalCount, journalCountFound := payloadCountOf(reading.Payload, catalogReadingJournalCountField)
    if false == productCountFound || false == journalCountFound {
        return false, fmt.Errorf("the reading's payload carries no counts to archive: %q", reading.Payload)
    }

    appendErr := readingRepository.Append(runtimeInstance, &repository.CatalogReadingRecord{
        TakenAt:      ArchivedInstantOf(reading.RecordedAt),
        Headline:     reading.Headline,
        Payload:      reading.Payload,
        ProductCount: productCount,
        JournalCount: journalCount,
    })
    if nil == appendErr {
        return true, nil
    }

    if true == errors.Is(appendErr, repository.ErrReadingAlreadyRecorded) {
        return false, nil
    }

    return false, appendErr
}

func (instance *CatalogReportService) readingRepositoryOf(runtimeInstance melodycontainercontract.Runtime) (repository.CatalogReadingRepository, error) {
    return melodyruntime.FromRuntime[repository.CatalogReadingRepository](
        runtimeInstance,
        repository.ServiceCatalogReadingRepository,
    )
}

func ArchivedInstantOf(recordedAt time.Time) time.Time {
    return recordedAt.UTC().Truncate(time.Second)
}


func (instance *CatalogReportService) RecentReadings(runtimeInstance melodycontainercontract.Runtime, limit int) ([]*repository.CatalogReadingRecord, error) {
    readingRepository, resolveErr := instance.readingRepositoryOf(runtimeInstance)
    if nil != resolveErr {
        return nil, resolveErr
    }

    return readingRepository.Recent(runtimeInstance, limit)
}

func payloadFieldOf(payload string, field string) (string, bool) {
    fieldIndex := strings.Index(payload, field)
    if 0 > fieldIndex {
        return "", false
    }

    value := payload[fieldIndex+len(field):]
    if separatorIndex := strings.IndexByte(value, ' '); 0 <= separatorIndex {
        value = value[:separatorIndex]
    }

    return value, true
}

func payloadCountOf(payload string, field string) (int, bool) {
    value, found := payloadFieldOf(payload, field)
    if false == found {
        return 0, false
    }

    count, parseErr := strconv.Atoi(value)
    if nil != parseErr || 0 > count {
        return 0, false
    }

    return count, true
}

func recordedAtOf(payload string) (time.Time, bool) {
    value, found := payloadFieldOf(payload, catalogReadingRecordedAtField)
    if false == found {
        return time.Time{}, false
    }

    recordedAt, parseErr := time.Parse(time.RFC3339, value)
    if nil != parseErr {
        return time.Time{}, false
    }

    return recordedAt, true
}

func (instance *CatalogReportService) Title() string {
    return instance.catalogTitle
}

func (instance *CatalogReportService) Headline(productCount int) string {
    return instance.formatter.Format(instance.catalogTitle, productCount)
}

func (instance *CatalogReportService) PageSize() int {
    return instance.maxItemsPerPage
}


func (instance *CatalogReportService) RefreshInterval() time.Duration {
    return instance.refreshInterval
}

/* outside the "service." namespace, where the framework refuses a scoped registration */
const ServiceRequestReportTrail = "service-example-reporting-request-trail"

const ServiceCatalogJournalSource = "service.example.reporting_catalog_journal_source"

//melody:scoped
//melody:service ServiceRequestReportTrail
func NewRequestReportTrail(
    requestContext *melodyhttp.RequestContext,
    formatter *ReportFormatter,
    journalSource CatalogJournalSource,
    clockInstance melodyclockcontract.Clock,
) (*RequestReportTrail, error) {
    if nil == journalSource {
        return nil, melodyexception.NewError("the request report trail needs a catalogue journal source", nil, nil)
    }

    return &RequestReportTrail{
        requestContext: requestContext,
        formatter:      formatter,
        journalSource:  journalSource,
        clock:          clockInstance,
        entries:        make([]*repository.CatalogJournalEntry, 0, 4),
    }, nil
}

type CatalogJournalSource func(ctx context.Context) (repository.CatalogJournalRepository, melodycontainercontract.Runtime, error)

type RequestReportTrail struct {
    requestContext *melodyhttp.RequestContext
    formatter      *ReportFormatter
    journalSource  CatalogJournalSource
    clock          melodyclockcontract.Clock
    entries        []*repository.CatalogJournalEntry
}

func (instance *RequestReportTrail) RequestId() string {
    return instance.requestContext.RequestId()
}

func (instance *RequestReportTrail) Record(actor string, action string, subject string, subjectId string) {
    instance.entries = append(instance.entries, &repository.CatalogJournalEntry{
        RequestId:  instance.requestContext.RequestId(),
        Actor:      actor,
        Action:     action,
        Subject:    subject,
        SubjectId:  subjectId,
        RecordedAt: instance.clock.Now().UTC(),
    })
}

func (instance *RequestReportTrail) Flush(runtimeInstance melodycontainercontract.Runtime) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "reporting.RequestReportTrail.Flush"); nil != refuseErr {
        return refuseErr
    }

    if 0 == len(instance.entries) {
        return nil
    }

    journalRepository, _, journalErr := instance.journalSource(runtimeInstance.Context())
    if nil != journalErr {
        return journalErr
    }

    return instance.flushInto(runtimeInstance, journalRepository)
}

func (instance *RequestReportTrail) flushInto(runtimeInstance melodycontainercontract.Runtime, journalRepository repository.CatalogJournalRepository) error {
    appendErr := journalRepository.AppendBatch(runtimeInstance, instance.entries)
    if nil != appendErr {
        return appendErr
    }

    instance.entries = make([]*repository.CatalogJournalEntry, 0, 4)

    return nil
}

func (instance *RequestReportTrail) CloseWithContext(closeContext context.Context) error {
    if 0 == len(instance.entries) {
        return nil
    }

    journalRepository, closeRuntime, journalErr := instance.journalSource(closeContext)
    if nil != journalErr {
        return journalErr
    }

    return instance.flushInto(closeRuntime, journalRepository)
}

func (instance *RequestReportTrail) Entries() []string {
    copied := make([]string, 0, len(instance.entries))

    for _, entry := range instance.entries {
        copied = append(copied, entry.Action+" "+entry.Subject+" "+entry.SubjectId)
    }

    return copied
}

func (instance *RequestReportTrail) Summary() string {
    return instance.formatter.Format(instance.requestContext.RequestId(), len(instance.entries))
}
