package redisnode

import (
    "context"
    "net"
    "sort"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/redis/rueidis"
)

/* Kind is what a node answered to ROLE. */
type Kind int

const (
    /* KindUnknown is a node that answered ROLE with a server error (an ACL without @admin, a proxy) or an unknown role: it is walked, as every node was before roles were asked */
    KindUnknown Kind = iota
    KindMaster
    KindReplica
)

/* Role is a node's answer to ROLE; a master names the addresses of its replicas. */
type Role struct {
    Kind     Kind
    Replicas []string
}

/* ReadRole asks one node ROLE; a server error answers KindUnknown, a node that does not answer answers the error. */
func ReadRole(ctx context.Context, node rueidis.Client) (Role, error) {
    response := node.Do(ctx, node.B().Role().Build())
    if responseErr := response.Error(); nil != responseErr {
        if _, isRedisErr := rueidis.IsRedisErr(responseErr); true == isRedisErr {
            return Role{Kind: KindUnknown}, nil
        }

        return Role{}, responseErr
    }

    array, arrayErr := response.ToArray()
    if nil != arrayErr || 0 == len(array) {
        return Role{Kind: KindUnknown}, nil
    }

    name, nameErr := array[0].ToString()
    if nil != nameErr {
        return Role{Kind: KindUnknown}, nil
    }

    switch strings.ToLower(name) {
    case "master":
        return Role{Kind: KindMaster, Replicas: replicaAddresses(array)}, nil
    case "slave", "replica":
        return Role{Kind: KindReplica}, nil
    }

    return Role{Kind: KindUnknown}, nil
}

/* replicaAddresses reads the [ip, port, offset] entries of a master's ROLE answer */
func replicaAddresses(array []rueidis.RedisMessage) []string {
    if 3 > len(array) {
        return nil
    }

    entries, entriesErr := array[2].ToAny()
    if nil != entriesErr {
        return nil
    }

    return replicaAddressesOf(entries)
}

/* replicaAddressesOf reads the decoded entries of a master's ROLE answer; a port is a string or, from some servers, an integer, and an entry of another shape is skipped */
func replicaAddressesOf(entries any) []string {
    list, isList := entries.([]any)
    if false == isList {
        return nil
    }

    addresses := make([]string, 0, len(list))
    for _, entry := range list {
        fields, isFields := entry.([]any)
        if false == isFields || 2 > len(fields) {
            continue
        }

        host, isHost := fields[0].(string)
        if false == isHost {
            continue
        }

        var port string
        switch value := fields[1].(type) {
        case string:
            port = value
        case int64:
            port = strconv.FormatInt(value, 10)
        default:
            continue
        }

        addresses = append(addresses, net.JoinHostPort(host, port))
    }

    return addresses
}

/* Walked answers the nodes a keyspace walk scans; a silent node is left out only when an answering master names it its replica. */
func Walked[Node any](nodes map[string]Node, read func(address string, node Node) (Role, error)) ([]Node, error) {
    addresses := make([]string, 0, len(nodes))
    for address := range nodes {
        addresses = append(addresses, address)
    }
    sort.Strings(addresses)

    roles := make(map[string]Role, len(addresses))
    failures := make(map[string]error)
    namedReplicas := make(map[string]bool)

    for _, address := range addresses {
        role, roleErr := read(address, nodes[address])
        if nil != roleErr {
            failures[address] = roleErr

            continue
        }

        roles[address] = role
        if KindMaster == role.Kind {
            for _, replica := range role.Replicas {
                namedReplicas[normalizedAddress(replica)] = true
            }
        }
    }

    walked := make([]Node, 0, len(addresses))
    for _, address := range addresses {
        if roleErr, failed := failures[address]; true == failed {
            if true == namedReplicas[normalizedAddress(address)] {
                continue
            }

            return nil, exception.NewError(
                "redis node answered no role and no master names it a replica",
                exceptioncontract.Context{
                    "address": address,
                },
                roleErr,
            )
        }

        if KindReplica == roles[address].Kind {
            continue
        }

        walked = append(walked, nodes[address])
    }

    if 0 == len(walked) {
        return nil, exception.NewError(
            "redis walk found no master among the client's nodes",
            exceptioncontract.Context{
                "nodes": len(addresses),
            },
            nil,
        )
    }

    return walked, nil
}

func normalizedAddress(address string) string {
    return strings.ToLower(address)
}
