package config

import (
    "reflect"
    "testing"

    handlercategory "github.com/precision-soft/melody/v4/.example/handler/category"
    handlercurrency "github.com/precision-soft/melody/v4/.example/handler/currency"
    handlerproduct "github.com/precision-soft/melody/v4/.example/handler/product"
    "github.com/precision-soft/melody/v4/.example/route"
    melodyopenapi "github.com/precision-soft/melody/v4/openapi"
)

func TestOpenApiDocument_CarriesTheApplicationVersion(t *testing.T) {
    info := (&Module{applicationVersion: "9.9.9"}).openApiDocumentInfo()

    if "9.9.9" != info.Version || "Melody Example API" != info.Title {
        t.Fatalf("expected the document versioned with the application, got %+v", info)
    }
}

func TestOpenApiRegistry_DescribesTheExampleRoutesWithTheirTypes(t *testing.T) {
    module := &Module{applicationVersion: "9.9.9"}
    module.buildOpenApi()

    expected := map[string]melodyopenapi.Descriptor{
        route.ProductsApiCreateName: {
            Summary:     "Create a product",
            Tags:        []string{OpenApiTagProducts},
            RequestType: melodyopenapi.TypeOf[handlerproduct.CreateRequest](),
            Responses:   []melodyopenapi.ResponseDescription{{Status: 201, Type: melodyopenapi.TypeOf[handlerproduct.ProductResponse]()}},
        },
        route.CategoriesApiCreateName: {
            Summary:     "Create a category",
            Tags:        []string{OpenApiTagCategories},
            RequestType: melodyopenapi.TypeOf[handlercategory.CreateRequest](),
            Responses:   []melodyopenapi.ResponseDescription{{Status: 201, Type: melodyopenapi.TypeOf[handlercategory.CategoryResponse]()}},
        },
        route.CategoriesApiUpdateName: {
            Summary:     "Rename a category",
            Tags:        []string{OpenApiTagCategories},
            RequestType: melodyopenapi.TypeOf[handlercategory.UpdateRequest](),
            Responses:   []melodyopenapi.ResponseDescription{{Status: 200, Type: melodyopenapi.TypeOf[handlercategory.CategoryResponse]()}},
        },
        route.CategoriesApiDeleteName: {
            Summary:     "Delete a category",
            Description: "Refused with 409 while a product sits in the category.",
            Tags:        []string{OpenApiTagCategories},
        },
        route.CurrenciesApiCreateName: {
            Summary:     "Create a currency",
            Tags:        []string{OpenApiTagCurrencies},
            RequestType: melodyopenapi.TypeOf[handlercurrency.CreateRequest](),
            Responses:   []melodyopenapi.ResponseDescription{{Status: 201, Type: melodyopenapi.TypeOf[handlercurrency.CurrencyResponse]()}},
        },
        route.ReportsApiExportName: {
            Summary:     "Export the reading archive",
            Description: "The readings of the history door, newest first under the same limit, as a text/csv attachment named catalog-readings-<date>.csv.",
            Tags:        []string{OpenApiTagReports},
        },
    }

    for routeName, expectedDescriptor := range expected {
        descriptor, exists := module.openApiRegistry.Get(routeName)
        if false == exists {
            t.Fatalf("expected %s to be described", routeName)
        }

        if false == reflect.DeepEqual(expectedDescriptor, descriptor) {
            t.Fatalf("unexpected descriptor of %s:\n got %+v\nwant %+v", routeName, descriptor, expectedDescriptor)
        }
    }
}

func TestOpenApiRegistry_DescribesThePictureUploadAsAMultipartBodyWithItsPicturePart(t *testing.T) {
    module := &Module{applicationVersion: "9.9.9"}
    module.buildOpenApi()

    descriptor, exists := module.openApiRegistry.Get(route.ProductsApiPictureUploadName)
    if false == exists || nil == descriptor.RequestBody || nil != descriptor.RequestType || true != descriptor.RequestBody.Required {
        t.Fatalf("expected the upload described by a required body and no request type, got %+v", descriptor)
    }

    multipart, held := descriptor.RequestBody.Content["multipart/form-data"]
    if false == held || 1 != len(descriptor.RequestBody.Content) || nil == multipart.Schema {
        t.Fatalf("expected a multipart/form-data body alone, got %v", descriptor.RequestBody.Content)
    }

    picture := multipart.Schema.Properties[handlerproduct.PictureFormField]
    if nil == picture || "binary" != picture.Format || false == reflect.DeepEqual([]string{handlerproduct.PictureFormField}, multipart.Schema.Required) {
        t.Fatalf("expected the required binary part %s, got %+v", handlerproduct.PictureFormField, multipart.Schema)
    }
}
