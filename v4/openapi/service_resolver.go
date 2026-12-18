package openapi

import (
    "context"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

const ServiceOpenApiRegistry = "service.openapi.registry"

const ServiceOpenApiInfo = "service.openapi.info"

func RegistryMustFromResolver(ctx context.Context, resolver containercontract.Resolver) *Registry {
    return container.MustFromResolver[*Registry](ctx, resolver, ServiceOpenApiRegistry)
}

/* InfoFromResolver answers the document Info the application registered, an empty Info and no error when none is registered, and the resolution's error when the registered one cannot be built. */
func InfoFromResolver(ctx context.Context, resolver containercontract.Resolver) (Info, error) {
    if true == exception.IsNil(resolver) || false == resolver.Has(ServiceOpenApiInfo) {
        return Info{}, nil
    }

    return container.FromResolver[Info](ctx, resolver, ServiceOpenApiInfo)
}
