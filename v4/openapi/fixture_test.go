package openapi

import (
    "context"
    "reflect"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
)

type createProductRequest struct {
    Name  string  `json:"name" validate:"notBlank,min=2"`
    Email string  `json:"email" validate:"email"`
    Price float64 `json:"price"`
}

type productResponse struct {
    Id   string `json:"id"`
    Name string `json:"name"`
}

func testValidationRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
}

func containsString(values []string, target string) bool {
    for _, value := range values {
        if target == value {
            return true
        }
    }
    return false
}

type genericPage[T any] struct {
    Items []T `json:"items"`
    Total int `json:"total"`
}

type genericPageUser struct {
    Name string `json:"name"`
}

/* responseBuilderOver answers a builder of the response direction over the caller's maps */
func responseBuilderOver(components map[string]*Schema, names map[reflect.Type]string) (*schemaBuilder, func()) {
    keyed := make(map[schemaKey]string, len(names))
    for schemaType, name := range names {
        keyed[schemaKey{schemaType: schemaType, direction: directionResponse}] = name
    }

    builder := newSchemaBuilder(keyed, nil)
    builder.components = components

    return builder, func() {
        for key, name := range keyed {
            names[key.schemaType] = name
        }
    }
}

func schemaFromType(targetType reflect.Type, components map[string]*Schema, names map[reflect.Type]string) *Schema {
    builder, keepNames := responseBuilderOver(components, names)
    defer keepNames()

    return builder.rootSchema(targetType)
}

func buildSchema(targetType reflect.Type, components map[string]*Schema, names map[reflect.Type]string, visited map[reflect.Type]bool) *Schema {
    builder, keepNames := responseBuilderOver(components, names)
    defer keepNames()
    builder.visited = visited

    return builder.buildSchemaAtDepth(targetType, 0)
}
