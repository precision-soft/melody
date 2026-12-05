package config

import (
    handlercategory "github.com/precision-soft/melody/v4/.example/handler/category"
    handlercurrency "github.com/precision-soft/melody/v4/.example/handler/currency"
    handlerproduct "github.com/precision-soft/melody/v4/.example/handler/product"
    "github.com/precision-soft/melody/v4/.example/route"
    melodyopenapi "github.com/precision-soft/melody/v4/openapi"
)

/* openApiDocumentInfo is read at registration, after Configure stamped the build's version on the module */
func (instance *Module) openApiDocumentInfo() melodyopenapi.Info {
    return melodyopenapi.Info{
        Title:   "Melody Example API",
        Version: instance.applicationVersion,
    }
}

const (
    OpenApiTagProducts   = "products"
    OpenApiTagCategories = "categories"
    OpenApiTagCurrencies = "currencies"
    OpenApiTagReports    = "reports"
)

/* the descriptors bind the handler types themselves, so the document cannot drift from validation */
func (instance *Module) buildOpenApi() {
    instance.openApiRegistry = melodyopenapi.NewRegistry()

    instance.openApiRegistry.Describe(route.ProductsApiCreateName, melodyopenapi.Descriptor{
        Summary:     "Create a product",
        Tags:        []string{OpenApiTagProducts},
        RequestType: melodyopenapi.TypeOf[handlerproduct.CreateRequest](),
        Responses:   []melodyopenapi.ResponseDescription{melodyopenapi.Response[handlerproduct.ProductResponse](201)},
    })

    instance.openApiRegistry.Describe(route.CategoriesApiCreateName, melodyopenapi.Descriptor{
        Summary:     "Create a category",
        Tags:        []string{OpenApiTagCategories},
        RequestType: melodyopenapi.TypeOf[handlercategory.CreateRequest](),
        Responses:   []melodyopenapi.ResponseDescription{melodyopenapi.Response[handlercategory.CategoryResponse](201)},
    })

    instance.openApiRegistry.Describe(route.CategoriesApiUpdateName, melodyopenapi.Descriptor{
        Summary:     "Rename a category",
        Tags:        []string{OpenApiTagCategories},
        RequestType: melodyopenapi.TypeOf[handlercategory.UpdateRequest](),
        Responses:   []melodyopenapi.ResponseDescription{melodyopenapi.Response[handlercategory.CategoryResponse](200)},
    })

    instance.openApiRegistry.Describe(route.CategoriesApiDeleteName, melodyopenapi.Descriptor{
        Summary:     "Delete a category",
        Description: "Refused with 409 while a product sits in the category.",
        Tags:        []string{OpenApiTagCategories},
    })

    instance.openApiRegistry.Describe(route.CurrenciesApiCreateName, melodyopenapi.Descriptor{
        Summary:     "Create a currency",
        Tags:        []string{OpenApiTagCurrencies},
        RequestType: melodyopenapi.TypeOf[handlercurrency.CreateRequest](),
        Responses:   []melodyopenapi.ResponseDescription{melodyopenapi.Response[handlercurrency.CurrencyResponse](201)},
    })

    /* a csv attachment, which no json schema describes */
    instance.openApiRegistry.Describe(route.ReportsApiExportName, melodyopenapi.Descriptor{
        Summary:     "Export the reading archive",
        Description: "The readings of the history door, newest first under the same limit, as a text/csv attachment named catalog-readings-<date>.csv.",
        Tags:        []string{OpenApiTagReports},
    })
}
