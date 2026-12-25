package redisnode

import (
    "context"
    "errors"
    "os"
    "reflect"
    "strings"
    "testing"
    "time"

    "github.com/redis/rueidis"
)

var errNodeDown = errors.New("dial tcp: connection refused")

func walkedNames(t *testing.T, nodes map[string]string, roles map[string]Role, failures map[string]error) ([]string, error) {
    t.Helper()

    return Walked(nodes, func(address string, node string) (Role, error) {
        if failure, failed := failures[address]; true == failed {
            return Role{}, failure
        }

        return roles[address], nil
    })
}

func clusterNodes(addresses ...string) map[string]string {
    nodes := make(map[string]string, len(addresses))
    for _, address := range addresses {
        nodes[address] = address
    }

    return nodes
}

func TestWalked_ScansOnlyTheMastersAndSkipsAnAnsweringReplica(t *testing.T) {
    nodes := clusterNodes("10.0.0.1:6379", "10.0.0.2:6379", "10.0.0.3:6379", "10.0.0.4:6379")
    roles := map[string]Role{
        "10.0.0.1:6379": {Kind: KindMaster, Replicas: []string{"10.0.0.3:6379"}},
        "10.0.0.2:6379": {Kind: KindMaster, Replicas: []string{"10.0.0.4:6379"}},
        "10.0.0.3:6379": {Kind: KindReplica},
        "10.0.0.4:6379": {Kind: KindReplica},
    }

    walked, walkedErr := walkedNames(t, nodes, roles, nil)
    if nil != walkedErr {
        t.Fatalf("walked: %v", walkedErr)
    }

    if false == reflect.DeepEqual([]string{"10.0.0.1:6379", "10.0.0.2:6379"}, walked) {
        t.Fatalf("expected the two masters alone, got %v", walked)
    }
}

func TestWalked_AnUnreachableReplicaAMasterNamesDoesNotFailTheWalk(t *testing.T) {
    nodes := clusterNodes("10.0.0.1:6379", "10.0.0.3:6379")
    roles := map[string]Role{
        "10.0.0.1:6379": {Kind: KindMaster, Replicas: []string{"10.0.0.3:6379"}},
    }

    walked, walkedErr := walkedNames(t, nodes, roles, map[string]error{"10.0.0.3:6379": errNodeDown})
    if nil != walkedErr {
        t.Fatalf("a replica that is down must not fail the walk, got %v", walkedErr)
    }

    if false == reflect.DeepEqual([]string{"10.0.0.1:6379"}, walked) {
        t.Fatalf("expected the master alone, got %v", walked)
    }
}

func TestWalked_AnUnreachableNodeNoMasterNamesFailsTheWalkNamingIt(t *testing.T) {
    nodes := clusterNodes("10.0.0.1:6379", "10.0.0.2:6379")
    roles := map[string]Role{
        "10.0.0.1:6379": {Kind: KindMaster},
    }

    _, walkedErr := walkedNames(t, nodes, roles, map[string]error{"10.0.0.2:6379": errNodeDown})
    if nil == walkedErr {
        t.Fatal("a node that answers no role and no master names may be a master: the walk must fail")
    }

    if false == errors.Is(walkedErr, errNodeDown) || false == strings.Contains(walkedErr.Error(), "no master names it a replica") {
        t.Fatalf("expected the refusal to carry the node's failure, got %v", walkedErr)
    }
}

func TestWalked_ANodeWhoseRoleTheServerWouldNotTellIsWalked(t *testing.T) {
    nodes := clusterNodes("10.0.0.1:6379", "10.0.0.2:6379")
    roles := map[string]Role{
        "10.0.0.1:6379": {Kind: KindUnknown},
        "10.0.0.2:6379": {Kind: KindUnknown},
    }

    walked, walkedErr := walkedNames(t, nodes, roles, nil)
    if nil != walkedErr {
        t.Fatalf("walked: %v", walkedErr)
    }

    if 2 != len(walked) {
        t.Fatalf("expected both nodes walked as before roles were asked, got %v", walked)
    }
}

func TestWalked_NodesThatAreAllReplicasAreRefusedRatherThanWalkingNothing(t *testing.T) {
    nodes := clusterNodes("10.0.0.3:6379")
    roles := map[string]Role{
        "10.0.0.3:6379": {Kind: KindReplica},
    }

    if _, walkedErr := walkedNames(t, nodes, roles, nil); nil == walkedErr || false == strings.Contains(walkedErr.Error(), "no master") {
        t.Fatalf("expected the refusal naming no master, got %v", walkedErr)
    }
}

func TestWalked_MatchesAReplicaAddressWhateverItsCase(t *testing.T) {
    nodes := clusterNodes("redis-a:6379", "Redis-B:6379")
    roles := map[string]Role{
        "redis-a:6379": {Kind: KindMaster, Replicas: []string{"redis-b:6379"}},
    }

    if _, walkedErr := walkedNames(t, nodes, roles, map[string]error{"Redis-B:6379": errNodeDown}); nil != walkedErr {
        t.Fatalf("expected the replica matched, got %v", walkedErr)
    }
}

func TestReplicaAddressesOf_ReadsAStringOrAnIntegerPortAndSkipsAnEntryOfAnotherShape(t *testing.T) {
    entries := []any{
        []any{"10.0.0.3", "6380", "1024"},
        []any{"10.0.0.4", int64(6381), "1024"},
        []any{"fe80::1", "6382", "0"},
        []any{"10.0.0.5"},
        []any{int64(7), "6383", "0"},
        []any{"10.0.0.6", 6384.5, "0"},
        "not an entry",
    }

    expected := []string{"10.0.0.3:6380", "10.0.0.4:6381", "[fe80::1]:6382"}
    if addresses := replicaAddressesOf(entries); false == reflect.DeepEqual(expected, addresses) {
        t.Fatalf("expected %v, got %v", expected, addresses)
    }

    if addresses := replicaAddressesOf("not a list"); 0 != len(addresses) {
        t.Fatalf("expected no address from an answer that is no list, got %v", addresses)
    }
}

func TestReadRole_TheLiveNodeAnswersMaster(t *testing.T) {
    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}, DisableCache: true})
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }
    t.Cleanup(client.Close)

    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()

    for nodeAddress, node := range client.Nodes() {
        role, roleErr := ReadRole(ctx, node)
        if nil != roleErr {
            t.Fatalf("ReadRole %s: %v", nodeAddress, roleErr)
        }

        if KindMaster != role.Kind {
            t.Fatalf("expected the single live node to answer master, got %+v", role)
        }
    }

    walked, walkedErr := Walked(client.Nodes(), func(address string, node rueidis.Client) (Role, error) {
        return ReadRole(ctx, node)
    })
    if nil != walkedErr || 1 != len(walked) {
        t.Fatalf("expected the one master walked, got %d nodes and %v", len(walked), walkedErr)
    }
}

func TestReplicaAddresses_ReadsAMastersRoleAnswerAsTheServerSendsIt(t *testing.T) {
    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}, DisableCache: true})
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }
    t.Cleanup(client.Close)

    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()

    array, arrayErr := client.Do(ctx, client.B().Eval().Script(`return {"master", 3129659, {{"10.0.0.3", "6380", "3129242"}, {"10.0.0.4", 6381, "3129543"}}}`).Numkeys(0).Build()).ToArray()
    if nil != arrayErr {
        t.Fatalf("eval: %v", arrayErr)
    }

    expected := []string{"10.0.0.3:6380", "10.0.0.4:6381"}
    if addresses := replicaAddresses(array); false == reflect.DeepEqual(expected, addresses) {
        t.Fatalf("expected %v, got %v", expected, addresses)
    }
}

func TestReadRole_ANodeThatDoesNotAnswerIsAnErrorNotARole(t *testing.T) {
    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping the live redis suite")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}, DisableCache: true})
    if nil != clientErr {
        t.Fatalf("could not reach redis at %s: %v", address, clientErr)
    }
    t.Cleanup(client.Close)

    cancelled, cancel := context.WithCancel(context.Background())
    cancel()

    if _, roleErr := ReadRole(cancelled, client); false == errors.Is(roleErr, context.Canceled) {
        t.Fatalf("expected the transport failure answered as an error, got %v", roleErr)
    }
}
