package security

import (
    "context"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* ServiceTokenNamespace names the token store's namespace on the shared redis, registered only when the store lives there */
const ServiceTokenNamespace = "service.example.security_token_namespace"

/* tokenNamespaceCallTimeout bounds each round trip of a clear, the bound the token store puts on its own */
const tokenNamespaceCallTimeout = time.Second

/* TokenNamespace is every key the redis token store writes — the device tokens, the per-account indexes and the revocation generations — under the one prefix the composition root hands it. The store has no door that empties it, and example:db:reset needs one: the reset removes the accounts through no door that publishes a deletion, and the reseed hands the identifiers out again, so a device token left standing would authenticate as the next holder of its identifier. A cleared generation hash comes back under another incarnation at its next read, so a bearer token stamped before the clear is refused rather than honoured by counters that started again from zero. A store that is the server process's own memory, without redis, is out of a console command's reach and has no namespace here. */
type TokenNamespace struct {
    connection *melodyrueidis.Connection
    prefix     string
}

/* NewTokenNamespace answers the namespace of a token store built with TokenStoreConfig.Prefix: the store writes every key under "{prefix}:" */
func NewTokenNamespace(connection *melodyrueidis.Connection, prefix string) *TokenNamespace {
    return &TokenNamespace{connection: connection, prefix: prefix}
}

/* TokenNamespaceFromResolver answers the namespace when the composition root registered one, and nil when the store is a process's own memory */
func TokenNamespaceFromResolver(ctx context.Context, resolver melodycontainercontract.Resolver) *TokenNamespace {
    namespace, resolveErr := melodycontainer.FromResolver[*TokenNamespace](ctx, resolver, ServiceTokenNamespace)
    if nil != resolveErr {
        return nil
    }

    return namespace
}

/* Clear deletes every key of the namespace and answers how many it deleted, walking it by SCAN so a large store is never asked for in one reply */
func (instance *TokenNamespace) Clear(runtimeInstance melodycontainercontract.Runtime) (int, error) {
    client, clientErr := instance.connection.ClientWithRuntime(runtimeInstance)
    if nil != clientErr {
        return 0, clientErr
    }

    ctx := runtimeInstance.Context()
    pattern := "{" + instance.prefix + "}:*"
    cursor := uint64(0)
    removed := 0

    for {
        scanContext, scanCancel := context.WithTimeout(ctx, tokenNamespaceCallTimeout)
        scan, scanErr := client.Do(
            scanContext,
            client.B().Scan().Cursor(cursor).Match(pattern).Count(500).Build(),
        ).AsScanEntry()
        scanCancel()
        if nil != scanErr {
            return removed, scanErr
        }

        if 0 < len(scan.Elements) {
            deleteContext, deleteCancel := context.WithTimeout(ctx, tokenNamespaceCallTimeout)
            deleted, deleteErr := client.Do(
                deleteContext,
                client.B().Del().Key(scan.Elements...).Build(),
            ).AsInt64()
            deleteCancel()
            if nil != deleteErr {
                return removed, deleteErr
            }

            removed = removed + int(deleted)
        }

        cursor = scan.Cursor
        if 0 == cursor {
            return removed, nil
        }
    }
}
