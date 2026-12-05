package cli

import (
    "fmt"
    "io"
    "strings"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* CacheClearCommand empties this application's cache namespace and nothing else. The entities are cached for ten minutes and cleared by name, before that, by the listeners that watch the write events, so a write that reaches a database through no door of this application, a row edited by hand or a restore, is served stale until its entry expires or something clears it. */
type CacheClearCommand struct{}

func NewCacheClearCommand() *CacheClearCommand {
    return &CacheClearCommand{}
}

func (instance *CacheClearCommand) Name() string {
    return "example:cache:clear"
}

func (instance *CacheClearCommand) Description() string {
    return "empties this application's cache namespace; the databases are not touched"
}

const cacheClearNamespaceFlag = "namespace"

func (instance *CacheClearCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{
        &melodyclicontract.StringFlag{
            Name:  cacheClearNamespaceFlag,
            Usage: "empties one namespace alone (" + strings.Join(examplecache.Namespaces(), ", ") + "); left out, the whole cache of this application",
        },
    }
}

func (instance *CacheClearCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    if false == commandContext.IsSet(cacheClearNamespaceFlag) {
        return clearCache(runtimeInstance, commandContext.Writer, "cache clear")
    }

    namespace := commandContext.String(cacheClearNamespaceFlag)
    if "" == namespace {
        return exception.NewError(
            "cache clear: --"+cacheClearNamespaceFlag+" is set and empty",
            exceptioncontract.Context{"flag": "--" + cacheClearNamespaceFlag, "declared": strings.Join(examplecache.Namespaces(), ", ")},
            nil,
        )
    }

    return clearNamespace(runtimeInstance, commandContext.Writer, namespace)
}

func clearNamespace(runtimeInstance melodycontainercontract.Runtime, writer io.Writer, namespace string) error {
    serviceName, declared := examplecache.NamespaceServiceName(namespace)
    if false == declared {
        return exception.NewError(
            "cache clear: the namespace is not one this application declares",
            exceptioncontract.Context{"namespace": namespace, "declared": strings.Join(examplecache.Namespaces(), ", ")},
            nil,
        )
    }

    cacheInstance, resolveErr := melodyruntime.FromRuntime[melodycachecontract.Cache](runtimeInstance, serviceName)
    if nil != resolveErr {
        return resolveErr
    }

    if clearErr := melodycache.For(runtimeInstance, cacheInstance).Clear(); nil != clearErr {
        return exception.NewError("cache clear: clearing the namespace did not complete", exceptioncontract.Context{"namespace": namespace}, clearErr)
    }

    fmt.Fprintln(writer, "cache cleared: the "+namespace+" namespace alone of "+cacheClearedScope(runtimeInstance))

    return nil
}

/* clearCache empties the cache and says so, the one spelling of the clear for this command and for example:db:reset after it reseeds, naming the caller in a failure. On redis the clear is a SCAN of the whole keyspace filtered on this application's prefix, under the backend's one-second command budget. A reset writes through no door that dispatches a write event, so without the clear an account it removed would keep authenticating from the cache; on the in-process fallback the clear reaches this process alone, which the line says, and a failed clear takes the exit code. */
func clearCache(runtimeInstance melodycontainercontract.Runtime, writer io.Writer, caller string) error {
    cacheInstance, cacheErr := resolveCache(runtimeInstance)
    if nil != cacheErr {
        return cacheErr
    }

    return clearResolvedCache(runtimeInstance, cacheInstance, writer, caller)
}

func resolveCache(runtimeInstance melodycontainercontract.Runtime) (melodycachecontract.Cache, error) {
    return melodyruntime.FromRuntime[melodycachecontract.Cache](
        runtimeInstance,
        melodycache.ServiceCache,
    )
}

/* clearResolvedCache is the clear over a cache already resolved, for example:db:reset, which resolves it before its first drop so a cache it cannot reach refuses the reset before anything is touched. */
func clearResolvedCache(runtimeInstance melodycontainercontract.Runtime, cacheInstance melodycachecontract.Cache, writer io.Writer, caller string) error {
    if clearErr := melodycache.For(runtimeInstance, cacheInstance).Clear(); nil != clearErr {
        return exception.NewError(caller+": clearing the cache did not complete", nil, clearErr)
    }

    fmt.Fprintln(writer, "cache cleared: "+cacheClearedScope(runtimeInstance))

    return nil
}

var _ melodyclicontract.Command = (*CacheClearCommand)(nil)
