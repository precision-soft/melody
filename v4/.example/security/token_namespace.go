package security

import (
    "context"
    "errors"
    "fmt"
    "sort"
    "strings"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/redis/rueidis"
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

/* NewTokenNamespace answers the namespace of a token store built with TokenStoreConfig.KeyPrefix: the store writes every key under "{prefix}:" */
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

/* Clear scans every master, since a keyless SCAN on a cluster lands on one arbitrary node; a node that fails is reported after the others were cleared */
func (instance *TokenNamespace) Clear(runtimeInstance melodycontainercontract.Runtime) (int, error) {
    client, clientErr := instance.connection.ClientWithRuntime(runtimeInstance)
    if nil != clientErr {
        return 0, clientErr
    }

    addresses := make([]string, 0)
    nodes := client.Nodes()
    for address := range nodes {
        addresses = append(addresses, address)
    }
    sort.Strings(addresses)

    removed := 0
    var clearErr error
    for _, address := range addresses {
        replica, roleErr := isReplica(runtimeInstance.Context(), nodes[address])
        if nil != roleErr {
            clearErr = errors.Join(clearErr, fmt.Errorf("token namespace clear could not ask %s its role: %w", address, roleErr))

            continue
        }

        if true == replica {
            continue
        }

        nodeRemoved, nodeErr := instance.clearNode(runtimeInstance.Context(), client, nodes[address])
        removed = removed + nodeRemoved
        if nil != nodeErr {
            clearErr = errors.Join(clearErr, fmt.Errorf("token namespace clear failed on %s: %w", address, nodeErr))
        }
    }

    return removed, clearErr
}

/* isReplica asks a node ROLE; a node that answers ROLE with a server error (an ACL without @admin, a proxy) is scanned, as a master would be */
func isReplica(ctx context.Context, node rueidis.Client) (bool, error) {
    roleContext, roleCancel := context.WithTimeout(ctx, tokenNamespaceCallTimeout)
    defer roleCancel()

    response := node.Do(roleContext, node.B().Role().Build())
    if responseErr := response.Error(); nil != responseErr {
        if _, isRedisErr := rueidis.IsRedisErr(responseErr); true == isRedisErr {
            return false, nil
        }

        return false, responseErr
    }

    array, arrayErr := response.ToArray()
    if nil != arrayErr || 0 == len(array) {
        return false, nil
    }

    name, nameErr := array[0].ToString()
    if nil != nameErr {
        return false, nil
    }

    return "slave" == strings.ToLower(name) || "replica" == strings.ToLower(name), nil
}

/* clearNode scans one master and deletes each page through the client in one DEL, since every key carries the {prefix} hash tag and so sits in one slot */
func (instance *TokenNamespace) clearNode(ctx context.Context, client rueidis.Client, node rueidis.Client) (int, error) {
    pattern := "{" + instance.prefix + "}:*"
    cursor := uint64(0)
    removed := 0

    for {
        scanContext, scanCancel := context.WithTimeout(ctx, tokenNamespaceCallTimeout)
        scan, scanErr := node.Do(
            scanContext,
            node.B().Scan().Cursor(cursor).Match(pattern).Count(500).Build(),
        ).AsScanEntry()
        scanCancel()
        if nil != scanErr {
            return removed, scanErr
        }

        if 0 < len(scan.Elements) {
            deleteContext, deleteCancel := context.WithTimeout(ctx, tokenNamespaceCallTimeout)
            deleted, deleteErr := client.Do(deleteContext, client.B().Del().Key(scan.Elements...).Build()).AsInt64()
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
