package cli

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "io"
    "slices"
    "strconv"
    "strings"
    "testing"
    "time"

    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type refusingCategoryRepository struct {
    repository.CategoryRepository
}

func (instance *refusingCategoryRepository) All(ctx context.Context) ([]*entity.Category, error) {
    return nil, errors.New("zz category table unreachable")
}

type productListStores struct {
    products   repository.ProductRepository
    categories repository.CategoryRepository
    currencies repository.CurrencyRepository
}

func productListRuntimeOver(t *testing.T, requestContext context.Context, journal io.Writer, wrap func(stores productListStores) productListStores) (melodycontainercontract.Runtime, melodycachecontract.Cache, productListStores) {
    t.Helper()

    storage := persistence.NewCatalogStorage(nil)

    productRepository, productErr := repository.NewProductRepository(storage, &persistence.CatalogSchema{})
    if nil != productErr {
        t.Fatalf("build the product repository: %v", productErr)
    }
    categoryRepository, categoryErr := repository.NewCategoryRepository(storage, &persistence.CatalogSchema{})
    if nil != categoryErr {
        t.Fatalf("build the category repository: %v", categoryErr)
    }
    currencyRepository, currencyErr := repository.NewCurrencyRepository(storage, &persistence.CatalogSchema{})
    if nil != currencyErr {
        t.Fatalf("build the currency repository: %v", currencyErr)
    }

    seeded := productListStores{
        products:   productRepository,
        categories: categoryRepository,
        currencies: currencyRepository,
    }
    stores := wrap(seeded)

    clockInstance := melodyclock.NewFrozenClock(time.Date(2026, time.September, 23, 9, 0, 0, 0, time.UTC))
    cacheInstance := melodycache.NewManager(melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{Clock: clockInstance}), examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})

    categoryService := service.NewCategoryService(stores.categories, stores.products, cacheInstance, nil)
    currencyService := service.NewCurrencyService(stores.currencies, stores.products, cacheInstance, nil, clockInstance)
    productService := service.NewProductService(stores.products, categoryService, currencyService, cacheInstance, nil, clockInstance, time.Hour)

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })

    melodycontainer.MustRegister(containerInstance, melodylogging.ServiceLogger, func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
        return melodylogging.NewJsonLogger(journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug}), nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, service.ServiceProductService, func(resolver melodycontainercontract.Resolver) (*service.ProductService, error) {
        return productService, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, service.ServiceCategoryService, func(resolver melodycontainercontract.Resolver) (*service.CategoryService, error) {
        return categoryService, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, service.ServiceCurrencyService, func(resolver melodycontainercontract.Resolver) (*service.CurrencyService, error) {
        return currencyService, nil
    }, melodycontainer.RegisterOptions{})

    return melodyruntime.NewRun(requestContext, containerInstance.NewScope()), cacheInstance, seeded
}

type refusingCurrencyRepository struct {
    repository.CurrencyRepository
}

func (instance *refusingCurrencyRepository) All(ctx context.Context) ([]*entity.Currency, error) {
    return nil, errors.New("zz currency table unreachable")
}

func TestProductListCommandJournalsACurrencyNomenclatureItCouldNotRead(t *testing.T) {
    journal := &bytes.Buffer{}
    runtimeInstance, _, _ := productListRuntimeOver(t, context.Background(), journal, func(stores productListStores) productListStores {
        stores.currencies = &refusingCurrencyRepository{CurrencyRepository: stores.currencies}

        return stores
    })

    if runErr := runProductList(runtimeInstance, &bytes.Buffer{}); nil != runErr {
        t.Fatalf("expected the listing to render over an unreadable currency nomenclature, got %v", runErr)
    }

    if false == strings.Contains(journal.String(), "\"nomenclature\":\"currency\"") || false == strings.Contains(journal.String(), "zz currency table unreachable") {
        t.Errorf("expected the lost currency nomenclature to be journaled with its cause, got %q", journal.String())
    }
}

func TestProductListCommandJournalsANomenclatureItCouldNotRead(t *testing.T) {
    journal := &bytes.Buffer{}
    runtimeInstance, _, _ := productListRuntimeOver(t, context.Background(), journal, func(stores productListStores) productListStores {
        stores.categories = &refusingCategoryRepository{CategoryRepository: stores.categories}

        return stores
    })

    output := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, output); nil != runErr {
        t.Fatalf("expected the listing to render over an unreadable nomenclature, got %v", runErr)
    }

    if false == strings.Contains(output.String(), "product list: limit=") || false == strings.Contains(output.String(), "| ID ") {
        t.Errorf("expected the limit line and the table in the command's writer, got %q", output.String())
    }

    if false == strings.Contains(journal.String(), "\"nomenclature\":\"category\"") || false == strings.Contains(journal.String(), "zz category table unreachable") {
        t.Errorf("expected the lost category nomenclature to be journaled with its cause, got %q", journal.String())
    }

    if true == strings.Contains(journal.String(), "\"nomenclature\":\"currency\"") {
        t.Errorf("the currency nomenclature read and was journaled as lost: %q", journal.String())
    }
}

func TestProductListCommandReadsThroughItsContext(t *testing.T) {
    for _, stalled := range []string{"product", "category", "currency"} {
        t.Run("the "+stalled+" listing", func(t *testing.T) {
            journal := &bytes.Buffer{}
            runtimeInstance, cacheInstance, seeded := productListRuntimeOver(t, endedContext(), journal, func(stores productListStores) productListStores {
                switch stalled {
                case "product":
                    stores.products = &stalledProductRepository{ProductRepository: stores.products}
                case "category":
                    stores.categories = &stalledCategoryRepository{CategoryRepository: stores.categories}
                default:
                    stores.currencies = &stalledCurrencyRepository{CurrencyRepository: stores.currencies}
                }

                return stores
            })

            if "product" != stalled {
                products, productsErr := seeded.products.All(context.Background())
                primeListing(t, cacheInstance, service.CacheKeyProductList, products, productsErr)
            }
            if "category" != stalled {
                categories, categoriesErr := seeded.categories.All(context.Background())
                primeListing(t, cacheInstance, service.CacheKeyCategoryList, categories, categoriesErr)
            }
            if "currency" != stalled {
                currencies, currenciesErr := seeded.currencies.All(context.Background())
                primeListing(t, cacheInstance, service.CacheKeyCurrencyList, currencies, currenciesErr)
            }

            if runErr := runProductList(runtimeInstance, &bytes.Buffer{}); false == errors.Is(runErr, context.Canceled) {
                t.Fatalf("expected the run interrupted over the %s listing to end on its context, got %v", stalled, runErr)
            }

            if true == strings.Contains(journal.String(), "\"nomenclature\"") {
                t.Fatalf("the interrupted run journaled a nomenclature as rendered in dashes: %q", journal.String())
            }
        })
    }
}

func primeListing(t *testing.T, cacheInstance melodycachecontract.Cache, cacheKey string, listing any, listingErr error) {
    t.Helper()

    if nil != listingErr {
        t.Fatalf("read %s: %v", cacheKey, listingErr)
    }

    if setErr := cacheInstance.Set(exampleTestRuntime(), cacheKey, listing, melodybound.UnlimitedDuration(), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("prime %s: %v", cacheKey, setErr)
    }
}

/* with the engine's inferred base --limit=010 would read as eight and --limit=08 would be refused */
func TestProductListCommand_IntegerFlagsParseInBaseTen(t *testing.T) {
    for _, flagName := range []string{"limit"} {
        for spelling, expected := range map[string]int{"010": 10, "08": 8} {
            observed := -1

            engineCommand := &melodyclicontract.CommandContext{
                Name:  "probe",
                Flags: (&ProductListCommand{}).Flags(),
                ExitErrHandler: func(context.Context, *melodyclicontract.CommandContext, error) {
                },
                Action: func(_ context.Context, actionCommand *melodyclicontract.CommandContext) error {
                    observed = actionCommand.Int(flagName)

                    return nil
                },
            }

            if runErr := engineCommand.Run(context.Background(), []string{"probe", "--" + flagName + "=" + spelling}); nil != runErr {
                t.Fatalf("expected --%s=%s to parse, got %v", flagName, spelling, runErr)
            }

            if expected != observed {
                t.Fatalf("expected --%s=%s to read as %d, got %d", flagName, spelling, expected, observed)
            }
        }
    }
}

func TestProductListCommand_PrintsTheViewColumnsWithoutCounting(t *testing.T) {
    runtimeInstance, _, stores := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })
    productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

    products, listErr := stores.products.All(context.Background())
    if nil != listErr || 0 == len(products) {
        t.Fatalf("expected seeded products, got %d (%v)", len(products), listErr)
    }
    viewedId := products[0].Id

    for range 2 {
        if _, recordErr := productService.RecordView(runtimeInstance, viewedId); nil != recordErr {
            t.Fatalf("record: %v", recordErr)
        }
    }

    output := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, output); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    lines := strings.Split(output.String(), "\n")
    if false == strings.Contains(lines[0], "views_window=1h0m0s") || "VIEWS" != tableCells(lines[2])[5] || "VIEWS_WINDOW" != tableCells(lines[2])[6] {
        t.Fatalf("expected the window on the first line and the two view columns, got %q", output.String())
    }

    for _, line := range lines[4:] {
        if "" == line {
            continue
        }

        expected := []string{"0", "0"}
        if viewedId == tableCells(line)[0] {
            expected = []string{"2", "2"}
        }

        if cells := tableCells(line); expected[0] != cells[5] || expected[1] != cells[6] {
            t.Fatalf("expected the row to carry %v, got %q", expected, line)
        }
    }

    views, viewsErr := productService.Views(runtimeInstance, viewedId)
    if nil != viewsErr || 2 != views.Total || 2 != views.Daily {
        t.Fatalf("expected the listing to have counted nothing, got %+v (%v)", views, viewsErr)
    }
}

func TestProductListCommand_RendersUnreadableViewsAsDashesAndJournalsOnce(t *testing.T) {
    journal := &bytes.Buffer{}
    runtimeInstance, cacheInstance, stores := productListRuntimeOver(t, context.Background(), journal, func(stores productListStores) productListStores { return stores })

    products, listErr := stores.products.All(context.Background())
    if nil != listErr || 2 > len(products) {
        t.Fatalf("expected two seeded products, got %d (%v)", len(products), listErr)
    }

    for _, product := range products {
        if setErr := cacheInstance.Set(runtimeInstance, service.CacheKeyProductViews(product.Id), "not a count", melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("prime: %v", setErr)
        }
    }

    output := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, output); nil != runErr {
        t.Fatalf("expected the listing to render over unreadable counters, got %v", runErr)
    }

    rows := productRowCells(output.String())
    if len(products) != len(rows) {
        t.Fatalf("expected a row per product, got %q", output.String())
    }

    for _, cells := range rows {
        if "-" != cells[5] || "-" != cells[6] {
            t.Fatalf("expected the unreadable counters rendered as dashes, got %q", cells)
        }
    }

    if false == strings.Contains(output.String(), "view counters rendered as dashes") {
        t.Fatalf("expected the loss named among the warnings, got %q", output.String())
    }

    if 1 != strings.Count(journal.String(), "view counters it could not read") {
        t.Fatalf("expected the loss journaled once per run, got %q", journal.String())
    }
}

func productRowCells(output string) [][]string {
    rows := make([][]string, 0)
    for _, line := range strings.Split(output, "\n") {
        if false == strings.HasPrefix(strings.TrimSpace(line), "|") {
            continue
        }

        if cells := tableCells(line); true == strings.HasPrefix(cells[0], "prod-") {
            rows = append(rows, cells)
        }
    }

    return rows
}

func tableCells(line string) []string {
    cells := splitOnUnescapedPipes(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "|"), "|"))
    for index, cell := range cells {
        cells[index] = strings.TrimSpace(cell)
    }

    return cells
}

/* splitOnUnescapedPipes splits a table line on the separators only: a backslash and the rune after it are one escape, so a spelled-out \| is cell text */
func splitOnUnescapedPipes(line string) []string {
    cells := make([]string, 0)
    var cell strings.Builder
    escaped := false
    for _, character := range line {
        if true == escaped {
            cell.WriteRune(character)
            escaped = false

            continue
        }

        if '\\' == character {
            cell.WriteRune(character)
            escaped = true

            continue
        }

        if '|' == character {
            cells = append(cells, cell.String())
            cell.Reset()

            continue
        }

        cell.WriteRune(character)
    }

    return append(cells, cell.String())
}

/* runProductList runs the command through the engine over its declared flags, so a flag left out reads back its declared default */
func runProductList(runtimeInstance melodycontainercontract.Runtime, writer io.Writer, arguments ...string) error {
    command := NewProductListCommand()
    engineCommand := &melodyclicontract.CommandContext{
        Name:   command.Name(),
        Flags:  command.Flags(),
        Writer: writer,
        ExitErrHandler: func(context.Context, *melodyclicontract.CommandContext, error) {
        },
        Action: func(_ context.Context, actionCommand *melodyclicontract.CommandContext) error {
            return command.Run(runtimeInstance, actionCommand)
        },
    }

    return engineCommand.Run(context.Background(), append([]string{command.Name()}, arguments...))
}

func TestProductListCommand_RendersThroughTheTableBuilderInTextAndJson(t *testing.T) {
    runtimeInstance, _, stores := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })

    products, listErr := stores.products.All(context.Background())
    if nil != listErr || 3 > len(products) {
        t.Fatalf("expected seeded products, got %d (%v)", len(products), listErr)
    }

    text := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, text, "--limit=2"); nil != runErr {
        t.Fatalf("text run: %v", runErr)
    }

    lines := strings.Split(text.String(), "\n")
    if "product list: limit=2 views_window=1h0m0s" != lines[0] || "ID" != tableCells(lines[2])[0] || false == strings.HasPrefix(lines[3], "| --") {
        t.Fatalf("expected the summary line and the framework's table, got %q", text.String())
    }
    if products[0].Id != tableCells(lines[4])[0] || products[1].Id != tableCells(lines[5])[0] || "" != lines[6] {
        t.Fatalf("expected the first two products and nothing after them, got %q", text.String())
    }

    document := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, document, "--format=json", "--limit=1", "--offset=1"); nil != runErr {
        t.Fatalf("json run: %v", runErr)
    }

    var decoded struct {
        Meta struct {
            Command string `json:"command"`
        } `json:"meta"`
        Data struct {
            Items  []productListItem `json:"items"`
            Total  int               `json:"total"`
            Limit  int               `json:"limit"`
            Offset int               `json:"offset"`
        } `json:"data"`
    }
    if decodeErr := json.Unmarshal(document.Bytes(), &decoded); nil != decodeErr {
        t.Fatalf("expected one json document, got %q: %v", document.String(), decodeErr)
    }

    if "product:list" != decoded.Meta.Command || len(products) != decoded.Data.Total || 1 != decoded.Data.Limit || 1 != decoded.Data.Offset {
        t.Fatalf("expected the window of the whole listing, got %+v", decoded)
    }
    if 1 != len(decoded.Data.Items) || products[1].Id != decoded.Data.Items[0].Id || products[1].Name != decoded.Data.Items[0].Name || nil == decoded.Data.Items[0].Views || 0 != *decoded.Data.Items[0].Views {
        t.Fatalf("expected the second product alone, got %+v", decoded.Data.Items)
    }
}

func TestProductListCommand_AWriterThatFailsExitsNonZero(t *testing.T) {
    runtimeInstance, _, _ := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })

    writeRefusal := errors.New("the pipe was closed")
    for _, format := range []string{"table", "json"} {
        if runErr := runProductList(runtimeInstance, &refusingWriter{refusal: writeRefusal}, "--format="+format); false == errors.Is(runErr, writeRefusal) {
            t.Errorf("expected a %s listing the writer refused to take the exit code, got %v", format, runErr)
        }
    }
}

func TestProductListCommand_EscapesControlCharactersInTheRows(t *testing.T) {
    runtimeInstance, _, stores := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })

    products, listErr := stores.products.All(context.Background())
    if nil != listErr || 0 == len(products) {
        t.Fatalf("expected seeded products, got %d (%v)", len(products), listErr)
    }

    forged := *products[0]
    forged.Name = "a\x1b[31mb"
    if _, updateErr := stores.products.Update(context.Background(), &forged); nil != updateErr {
        t.Fatalf("update: %v", updateErr)
    }

    output := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, output, "--limit=100"); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if true == strings.Contains(output.String(), "\x1b") || false == strings.Contains(output.String(), `a\x1b[31mb`) {
        t.Fatalf("expected the escape sequence spelled out, got %q", output.String())
    }
}

func TestProductListCommand_WithoutALimitPrintsTheDeclaredFive(t *testing.T) {
    runtimeInstance, _, stores := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })

    products, listErr := stores.products.All(context.Background())
    if nil != listErr || 0 == len(products) {
        t.Fatalf("expected seeded products, got %d (%v)", len(products), listErr)
    }

    for index := len(products); index <= productListDefaultLimit; index++ {
        extra := *products[0]
        extra.Id = ""
        extra.Name = "extra product " + strconv.Itoa(index)
        if createErr := stores.products.Create(context.Background(), &extra); nil != createErr {
            t.Fatalf("create: %v", createErr)
        }
    }

    output := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, output); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    lines := strings.Split(strings.TrimSpace(output.String()), "\n")
    if "product list: limit=5 views_window=1h0m0s" != lines[0] || 4+productListDefaultLimit != len(lines) {
        t.Fatalf("expected the summary, the header, the separator and five rows, got %q", output.String())
    }
}

/* seedTwelveProducts brings the in-memory catalogue to prod-1 … prod-12, so an order by identifier as text (prod-10 before prod-2) cannot pass for the repository's own */
func seedTwelveProducts(t *testing.T, stores productListStores) []string {
    t.Helper()

    products, listErr := stores.products.All(context.Background())
    if nil != listErr || 0 == len(products) {
        t.Fatalf("expected seeded products, got %d (%v)", len(products), listErr)
    }

    for index := len(products); 12 > index; index++ {
        extra := *products[0]
        extra.Id = ""
        extra.Name = "extra product " + strconv.Itoa(index)
        if createErr := stores.products.Create(context.Background(), &extra); nil != createErr {
            t.Fatalf("create: %v", createErr)
        }
    }

    products, listErr = stores.products.All(context.Background())
    if nil != listErr {
        t.Fatalf("list: %v", listErr)
    }

    identifierList := make([]string, 0, len(products))
    for _, product := range products {
        identifierList = append(identifierList, product.Id)
    }

    expected := make([]string, 0, 12)
    for index := 1; 12 >= index; index++ {
        expected = append(expected, "prod-"+strconv.Itoa(index))
    }
    if false == slices.Equal(expected, identifierList) {
        t.Fatalf("expected the repository to answer prod-1 … prod-12 in creation order, got %v", identifierList)
    }

    return identifierList
}

func TestProductListCommand_KeepsTheRepositoryOrderAndReversesItBeforeTheWindow(t *testing.T) {
    runtimeInstance, _, stores := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })
    identifierList := seedTwelveProducts(t, stores)
    reversedList := slices.Clone(identifierList)
    slices.Reverse(reversedList)

    for _, scenario := range []struct {
        arguments []string
        expected  []string
    }{
        {arguments: nil, expected: identifierList[:5]},
        {arguments: []string{"--order=asc", "--limit=2", "--offset=9"}, expected: []string{"prod-10", "prod-11"}},
        {arguments: []string{"--order=desc", "--limit=2"}, expected: []string{"prod-12", "prod-11"}},
        {arguments: []string{"--order=desc", "--limit=3", "--offset=2"}, expected: []string{"prod-10", "prod-9", "prod-8"}},
        {arguments: []string{"--order=desc", "--limit=100"}, expected: reversedList},
    } {
        output := &bytes.Buffer{}
        if runErr := runProductList(runtimeInstance, output, scenario.arguments...); nil != runErr {
            t.Fatalf("%v: %v", scenario.arguments, runErr)
        }

        printed := make([]string, 0, len(scenario.expected))
        for _, cells := range productRowCells(output.String()) {
            printed = append(printed, cells[0])
        }

        if false == slices.Equal(scenario.expected, printed) {
            t.Fatalf("%v: expected %v, got %v", scenario.arguments, scenario.expected, printed)
        }
    }
}

func TestProductListCommand_AZeroLimitPrintsNoProduct(t *testing.T) {
    runtimeInstance, _, _ := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })

    output := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, output, "--limit=0"); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if 0 != len(productRowCells(output.String())) || false == strings.Contains(output.String(), "product list: limit=0") {
        t.Fatalf("expected the summary and no product, got %q", output.String())
    }
}

type productListDocument struct {
    Meta struct {
        Flags struct {
            Limit *int `json:"limit"`
        } `json:"flags"`
    } `json:"meta"`
    Data struct {
        Items []map[string]any `json:"items"`
        Limit *int             `json:"limit"`
    } `json:"data"`
    Warnings []struct {
        Code    string         `json:"code"`
        Details map[string]any `json:"details"`
    } `json:"warnings"`
}

func decodeProductList(t *testing.T, runtimeInstance melodycontainercontract.Runtime, arguments ...string) productListDocument {
    t.Helper()

    document := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, document, append([]string{"--format=json"}, arguments...)...); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    var decoded productListDocument
    if decodeErr := json.Unmarshal(document.Bytes(), &decoded); nil != decodeErr {
        t.Fatalf("expected one json document, got %q: %v", document.String(), decodeErr)
    }

    return decoded
}

func TestProductListCommand_TheJsonDocumentReportsTheAppliedLimitNumbersAndZonedDates(t *testing.T) {
    runtimeInstance, _, _ := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores { return stores })

    for _, arguments := range [][]string{{}, {"--limit=2"}, {"--limit=0"}} {
        decoded := decodeProductList(t, runtimeInstance, arguments...)
        if nil == decoded.Meta.Flags.Limit || nil == decoded.Data.Limit || *decoded.Meta.Flags.Limit != *decoded.Data.Limit {
            t.Fatalf("%v: expected meta.flags.limit to agree with data.limit, got %v and %v", arguments, decoded.Meta.Flags.Limit, decoded.Data.Limit)
        }
    }

    decoded := decodeProductList(t, runtimeInstance)
    if productListDefaultLimit != *decoded.Data.Limit || 0 == len(decoded.Data.Items) || 0 != len(decoded.Warnings) {
        t.Fatalf("expected the declared limit, the items and no warning, got %+v", decoded)
    }

    for _, item := range decoded.Data.Items {
        for _, counter := range []string{"views", "viewsWindow"} {
            if _, isNumber := item[counter].(float64); false == isNumber {
                t.Fatalf("expected %s a number, got %#v", counter, item[counter])
            }
        }

        for _, date := range []string{"createdAt", "updatedAt"} {
            text, _ := item[date].(string)
            if _, parseErr := time.Parse(time.RFC3339, text); nil != parseErr {
                t.Fatalf("expected %s in RFC 3339, got %q", date, text)
            }
        }
    }
}

func TestProductListCommand_NamesWhatItCouldNotReadAndVerbosePrintsTheCause(t *testing.T) {
    runtimeInstance, cacheInstance, stores := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores {
        stores.categories = &refusingCategoryRepository{CategoryRepository: stores.categories}

        return stores
    })

    products, listErr := stores.products.All(context.Background())
    if nil != listErr || 0 == len(products) {
        t.Fatalf("expected seeded products, got %d (%v)", len(products), listErr)
    }

    for _, product := range products {
        if setErr := cacheInstance.Set(runtimeInstance, service.CacheKeyProductViews(product.Id), "not a count", melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("prime: %v", setErr)
        }
    }

    decoded := decodeProductList(t, runtimeInstance)
    codes := make([]string, 0, len(decoded.Warnings))
    for _, warning := range decoded.Warnings {
        codes = append(codes, warning.Code)
    }
    if false == slices.Equal([]string{ProductListWarningNomenclatureUnreadable, ProductListWarningViewsUnreadable}, codes) || "category" != decoded.Warnings[0].Details["nomenclature"] {
        t.Fatalf("expected the lost category nomenclature and the lost counters named, got %+v", decoded.Warnings)
    }

    for _, item := range decoded.Data.Items {
        if nil != item["views"] || nil != item["viewsWindow"] {
            t.Fatalf("expected unreadable counters as null, got %#v", item)
        }
    }

    quiet := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, quiet); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }
    verbose := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, verbose, "--verbose"); nil != runErr {
        t.Fatalf("verbose run: %v", runErr)
    }

    if true == strings.Contains(quiet.String(), "zz category table unreachable") || false == strings.Contains(verbose.String(), "zz category table unreachable") {
        t.Fatalf("expected the cause printed under --verbose only, got %q and %q", quiet.String(), verbose.String())
    }
}

type forgingProductRepository struct {
    repository.ProductRepository
}

/* All answers the first product with a pipe, a backslash and a line break in its identifier, name and description, at every offset a wrap at width 60 can fall on */
func (instance *forgingProductRepository) All(ctx context.Context) ([]*entity.Product, error) {
    products, listErr := instance.ProductRepository.All(ctx)
    if nil != listErr || 0 == len(products) {
        return products, listErr
    }

    forged := *products[0]
    forged.Id = "prod-1|\\\n" + strings.Repeat("i|\\\n", 6)
    forged.Name = strings.Repeat("n|\\\n", 12)
    forged.Description = "stored \\n beside a line break\n" + strings.Repeat("d|\\\n", 30)

    return append([]*entity.Product{&forged}, products[1:]...), nil
}

func TestProductListCommand_SpellsABackslashALineBreakAndAPipeOutAndTheWrapKeepsEveryEscapeWhole(t *testing.T) {
    runtimeInstance, _, _ := productListRuntimeOver(t, context.Background(), &bytes.Buffer{}, func(stores productListStores) productListStores {
        stores.products = &forgingProductRepository{ProductRepository: stores.products}

        return stores
    })

    output := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, output, "--limit=100", "--table-width=60"); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    headerCells := -1
    wrappedLines := 0
    for _, line := range strings.Split(output.String(), "\n") {
        if false == strings.HasPrefix(line, "|") || true == strings.HasPrefix(line, "| --") {
            continue
        }

        cells := splitOnUnescapedPipes(line)
        if -1 == headerCells {
            headerCells = len(cells)
        }
        if headerCells != len(cells) {
            t.Fatalf("expected every table line to carry the header's %d separators, got %d in %q of %q", headerCells, len(cells), line, output.String())
        }

        for _, cell := range cells {
            trimmed := strings.TrimRight(cell, " ")
            if 1 == (len(trimmed)-len(strings.TrimRight(trimmed, "\\")))%2 {
                t.Fatalf("expected no wrapped line to end inside an escape, got %q in %q", line, output.String())
            }
        }

        if "" == strings.TrimSpace(cells[1]) {
            wrappedLines++
        }
    }

    if 9+2 != headerCells || 0 == wrappedLines {
        t.Fatalf("expected nine columns and the forged row wrapped, got %d separators and %d continuation lines in %q", headerCells, wrappedLines, output.String())
    }

    unwrapped := &bytes.Buffer{}
    if runErr := runProductList(runtimeInstance, unwrapped, "--limit=1", "--table-width=100000"); nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    rows := productRowCells(unwrapped.String())
    if 1 != len(rows) || `prod-1\|\\\n`+strings.Repeat(`i\|\\\n`, 6) != rows[0][0] || strings.Repeat(`n\|\\\n`, 12) != rows[0][1] || false == strings.HasPrefix(rows[0][2], `stored \\n beside a line break\n`) {
        t.Fatalf("expected the identifier, the name and the description spelled out on one row, a stored \\n apart from a line break, got %q", unwrapped.String())
    }
}
