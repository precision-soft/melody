package cli

import (
    "slices"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/service"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodyclioutput "github.com/precision-soft/melody/v4/cli/output"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

const productListDefaultLimit = 5

/* ProductListWarningNomenclatureUnreadable and ProductListWarningViewsUnreadable are the warning codes of a listing that rendered a nomenclature or the view counters it could not read */
const (
    ProductListWarningNomenclatureUnreadable = "nomenclature_unreadable"
    ProductListWarningViewsUnreadable        = "views_unreadable"
)

/* productListDefaultTableWidth keeps a seeded row of the nine columns on one line */
const productListDefaultTableWidth = 240

type ProductListCommand struct{}

func NewProductListCommand() *ProductListCommand {
    return &ProductListCommand{}
}

func (instance *ProductListCommand) Name() string {
    return "product:list"
}

func (instance *ProductListCommand) Description() string {
    return "prints products in a table"
}

/* Flags declares the framework's standard set with --limit defaulting to five and --table-width to 240: an unset flag reads back the declared value both under the cli entry point and under melody:cron:run, whose dispatcher hands every scheduled command its declared flags, and the summary line "product list: limit=…" makes the honored default observable on a scheduled tick. --order keeps the repository's creation order or reverses it before the window, --verbose prints each warning's details, and a zero limit prints no product, as the standard set reads it. */
func (instance *ProductListCommand) Flags() []melodyclicontract.Flag {
    flags := melodyclioutput.StandardFlags()

    for _, flag := range flags {
        intFlag, isIntFlag := flag.(*melodyclicontract.IntFlag)
        if false == isIntFlag {
            continue
        }

        switch intFlag.Name {
        case melodyclioutput.FlagNameLimit:
            intFlag.Usage = "maximum number of products to print, at least 0 (left out = " + strconv.Itoa(productListDefaultLimit) + ")"
            intFlag.Value = productListDefaultLimit
        case melodyclioutput.FlagNameTableMaxWidth:
            intFlag.Usage = "max table width in characters, at least 1 (left out = " + strconv.Itoa(productListDefaultTableWidth) + ")"
            intFlag.Value = productListDefaultTableWidth
        }
    }

    return flags
}

type productListItem struct {
    Id           string `json:"id"`
    Name         string `json:"name"`
    Description  string `json:"description"`
    CategoryId   string `json:"categoryId"`
    CategoryName string `json:"categoryName"`
    CurrencyId   string `json:"currencyId"`
    CurrencyName string `json:"currencyName"`
    Views        *int64 `json:"views"`
    ViewsWindow  *int64 `json:"viewsWindow"`
    CreatedAt    string `json:"createdAt"`
    UpdatedAt    string `json:"updatedAt"`
}

func (instance *ProductListCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    startedAt := time.Now()

    parsedOption := melodyclioutput.ParseOptionsFromCommand(commandContext)
    /* the parser reads a width only when it was passed, so the command's own declared default is handed over here */
    parsedOption.TableMaxWidth = melodybound.Of(int(commandContext.Int(melodyclioutput.FlagNameTableMaxWidth)))

    option, normalizeOptionErr := melodyclioutput.NormalizeOptions(parsedOption)
    if nil != normalizeOptionErr {
        return normalizeOptionErr
    }

    productService := service.MustGetProductService(runtimeInstance.Context(), runtimeInstance.Scope())

    limit := int(commandContext.Int(melodyclioutput.FlagNameLimit))
    limitCount := melodybound.Of(limit)
    categoryService := service.MustGetCategoryService(runtimeInstance.Context(), runtimeInstance.Scope())
    currencyService := service.MustGetCurrencyService(runtimeInstance.Context(), runtimeInstance.Scope())

    products, listErr := productService.List(runtimeInstance)
    if nil != listErr {
        return listErr
    }

    totalProducts := len(products)
    /* the listing keeps the repository's order, by creation; desc reverses the whole listing before the window, so --limit takes the newest */
    products = slices.Clone(products)
    melodyclioutput.ApplySortOrder(products, option.Order)

    products, windowErr := melodyclioutput.WindowItems(products, limitCount, option.Offset)
    if nil != windowErr {
        return windowErr
    }

    headers := []string{
        "ID",
        "NAME",
        "DESCRIPTION",
        "CATEGORY",
        "CURRENCY",
        "VIEWS",
        "VIEWS_WINDOW",
        "CREATED_AT",
        "UPDATED_AT",
    }

    /* both nomenclatures are read once and answered from a map rather than looked up per product and per column; a name missing between the two reads renders as "-", while a nomenclature lost to the run's own interruption ends the run, since dashes would exit zero on a run the operator stopped. */
    categoryNameById, categoryListErr := nameById(runtimeInstance, categoryService.List, func(category *entity.Category) (string, string) {
        return category.Id, category.Name
    })
    if nil != categoryListErr && nil != runtimeInstance.Context().Err() {
        return categoryListErr
    }
    journalLostNomenclature(runtimeInstance, "category", categoryListErr)

    currencyNameById, currencyListErr := nameById(runtimeInstance, currencyService.List, func(currency *entity.Currency) (string, string) {
        return currency.Id, currency.Name
    })
    if nil != currencyListErr && nil != runtimeInstance.Context().Err() {
        return currencyListErr
    }
    journalLostNomenclature(runtimeInstance, "currency", currencyListErr)

    warningList := make([]productListWarning, 0)
    warningList = appendLostNomenclature(warningList, "category", categoryListErr)
    warningList = appendLostNomenclature(warningList, "currency", currencyListErr)

    builder := melodyclioutput.NewTableBuilder()
    builder.AddSummaryLine("product list: limit=" + strconv.Itoa(limit) + " views_window=" + productService.ViewsWindow().String())
    block := builder.AddBlock("", headers)

    items := make([]productListItem, 0, len(products))
    viewsLost := false

    for _, product := range products {
        if nil == product {
            continue
        }

        categoryId := product.CategoryId
        categoryName := nameOrDash(categoryNameById, categoryId)

        currencyId := product.CurrencyId
        currencyName := nameOrDash(currencyNameById, currencyId)

        /* the listing reads the counters without counting, so printing a product is no view of it */
        views, viewsErr := productService.Views(runtimeInstance, product.Id)
        var totalViews, windowViews *int64
        if nil == viewsErr {
            totalViews, windowViews = &views.Total, &views.Daily
        } else if false == viewsLost {
            viewsLost = true
            journalLostViews(runtimeInstance, product.Id, viewsErr)
            warningList = append(warningList, productListWarning{
                code:    ProductListWarningViewsUnreadable,
                message: "view counters rendered as dashes: they could not be read",
                details: map[string]any{"productId": product.Id, "cause": viewsErr.Error()},
            })
        }

        item := productListItem{
            Id:           product.Id,
            Name:         product.Name,
            Description:  product.Description,
            CategoryId:   categoryId,
            CategoryName: categoryName,
            CurrencyId:   currencyId,
            CurrencyName: currencyName,
            Views:        totalViews,
            ViewsWindow:  windowViews,
            CreatedAt:    product.CreatedAt.Format(time.RFC3339),
            UpdatedAt:    product.UpdatedAt.Format(time.RFC3339),
        }
        items = append(items, item)

        block.AddRow([]string{
            productListCell(item.Id),
            productListCell(item.Name),
            productListCell(item.Description),
            productListCell(item.CategoryName + "(" + item.CategoryId + ")"),
            productListCell(item.CurrencyName + "(" + item.CurrencyId + ")"),
            countOrDash(item.Views),
            countOrDash(item.ViewsWindow),
            product.CreatedAt.Format(time.DateTime),
            product.UpdatedAt.Format(time.DateTime),
        })
    }

    /* meta.flags reports the limit and the width the listing applied, declared defaults included */
    option.Limit = limitCount

    envelope := melodyclioutput.NewEnvelope(
        melodyclioutput.NewMeta(
            instance.Name(),
            melodyclioutput.MetaConfig{
                Arguments: commandContext.Args().Slice(),
                Options:   option,
                StartedAt: startedAt,
            },
        ),
    )
    for _, warning := range warningList {
        envelope.AddWarning(warning.code, warning.message, warning.details)
    }
    envelope.Table = builder.Build()
    envelope.Data = melodyclioutput.NewListPayload(
        items,
        melodyclioutput.ListPayloadConfig{
            Total:  totalProducts,
            Limit:  limitCount,
            Offset: option.Offset,
        },
    )
    envelope.Meta.DurationMilliseconds = time.Since(startedAt).Milliseconds()

    return melodyclioutput.Render(commandContext.Writer, envelope, option)
}

/* nameById reads a whole nomenclature once and keys its names by identifier. A read that fails answers an empty map beside its error, so every name renders as a dash, the listing keeps rendering, and the caller journals the loss. */
func nameById[Entity any](runtimeInstance melodycontainercontract.Runtime, list func(melodycontainercontract.Runtime) ([]*Entity, error), identify func(*Entity) (string, string)) (map[string]string, error) {
    entityList, listErr := list(runtimeInstance)
    if nil != listErr {
        return map[string]string{}, listErr
    }

    nameById := make(map[string]string, len(entityList))
    for _, entityInstance := range entityList {
        if nil == entityInstance {
            continue
        }

        identifier, name := identify(entityInstance)
        nameById[identifier] = name
    }

    return nameById, nil
}

/* journalLostNomenclature records a nomenclature the listing could not read. The
listing does not refuse over it — the products are what was asked for, and a column
of dashes is still a listing — but a column of dashes printed in silence reads as
products filed under nothing, so the loss goes to the journal with its cause. */
func journalLostNomenclature(runtimeInstance melodycontainercontract.Runtime, nomenclature string, listErr error) {
    if nil == listErr {
        return
    }

    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
        "product listing rendered a nomenclature it could not read as dashes",
        melodyexception.LogContext(listErr, melodyexception.LogContextOptions{Extra: melodyloggingcontract.Context{"nomenclature": nomenclature}}),
    )
}

type productListWarning struct {
    code    string
    message string
    details map[string]any
}

func appendLostNomenclature(warningList []productListWarning, nomenclature string, listErr error) []productListWarning {
    if nil == listErr {
        return warningList
    }

    return append(warningList, productListWarning{
        code:    ProductListWarningNomenclatureUnreadable,
        message: nomenclature + " names rendered as dashes: the nomenclature could not be read",
        details: map[string]any{"nomenclature": nomenclature, "cause": listErr.Error()},
    })
}

/* productListCell spells a backslash, a line break and the column separator out, the backslash first so a stored "\\n" stays apart from a line break, and an editor-written value cannot add a row or a column to the table */
func productListCell(value string) string {
    return strings.ReplaceAll(escapeControl(strings.ReplaceAll(value, "\\", "\\\\")), "|", "\\|")
}

func countOrDash(count *int64) string {
    if nil == count {
        return "-"
    }

    return strconv.FormatInt(*count, 10)
}

/* journalLostViews records, once per run, view counters the listing rendered as dashes */
func journalLostViews(runtimeInstance melodycontainercontract.Runtime, productId string, viewsErr error) {
    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
        "product listing rendered view counters it could not read as dashes",
        melodyexception.LogContext(viewsErr, melodyexception.LogContextOptions{Extra: melodyloggingcontract.Context{"productId": productId}}),
    )
}

/* nameOrDash answers a dash for an identifier it cannot resolve and for the empty identifier of a product filed under none. */
func nameOrDash(nameById map[string]string, identifier string) string {
    if "" == identifier {
        return "-"
    }

    name, exists := nameById[identifier]
    if false == exists {
        return "-"
    }

    return name
}

var _ melodyclicontract.Command = (*ProductListCommand)(nil)
