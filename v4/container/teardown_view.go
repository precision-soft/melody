package container

import (
    "sort"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* TeardownPlan answers what the teardown would do if it ran now, without running any of it, under the read lock; it is the door debug:container reads, reached through a type assertion. After Close it still lists every built service, without the inferred edges released with the teardown. */
func (instance *container) TeardownPlan() []containercontract.TeardownPlanEntry {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    plan := instance.teardownPlanLocked()

    entries := make([]containercontract.TeardownPlanEntry, 0, len(plan.closeOrder))

    /* the members of every ring the drain could not open, and nothing else */
    cycleMembers := make(map[string]struct{}, len(plan.cycleNodeKeys))
    for _, cycleNodeKey := range plan.cycleNodeKeys {
        cycleMembers[cycleNodeKey] = struct{}{}
    }

    for _, nodeKey := range plan.closeOrder {
        dependencies := make([]string, 0, len(plan.canonicalEdges[nodeKey]))

        for dependencyKey := range plan.canonicalEdges[nodeKey] {
            dependencies = append(dependencies, dependencyKey)
        }

        sort.Strings(dependencies)

        _, inCycle := cycleMembers[nodeKey]

        entries = append(
            entries,
            containercontract.TeardownPlanEntry{
                NodeKey:      nodeKey,
                WaveIndex:    plan.closeWaveIndexOf[nodeKey],
                Dependencies: dependencies,
                SerialGroup:  plan.unorderedGroupOf[nodeKey],
                Aliases:      append([]string(nil), plan.aliasesOf[nodeKey]...),
                Cycle:        inCycle,
            },
        )
    }

    return entries
}

/* TeardownRunsInWaves reports whether the teardown closes in waves, which it does unless ContainerConfig.TeardownSequential. */
func (instance *container) TeardownRunsInWaves() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.teardownInWaves
}

/* TeardownDeadlineOverrun answers a copy of the record of a teardown that overran its deadline, nil otherwise. */
func (instance *container) TeardownDeadlineOverrun() exceptioncontract.Context {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return cloneDeadlineRecord(instance.teardownDeadline)
}

/* TeardownWalkBudgetEnded answers, sorted, the nodes whose teardown walk the ContainerConfig.TeardownWalk.Nodes budget ended with items left to queue, so an edge past it was not gained; nil when none did. */
func (instance *container) TeardownWalkBudgetEnded() []string {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    if 0 == len(instance.teardownWalkBudgetEndedNodeKeys) {
        return nil
    }

    nodeKeys := make([]string, 0, len(instance.teardownWalkBudgetEndedNodeKeys))
    for nodeKey := range instance.teardownWalkBudgetEndedNodeKeys {
        nodeKeys = append(nodeKeys, nodeKey)
    }

    sort.Strings(nodeKeys)

    return nodeKeys
}

/* the doors reached through a type assertion on the concrete container, named once so the compiler holds the container to their shapes */
type declaredTeardownVerifier interface {
    VerifyDeclaredTeardownDependencies() error
}

type teardownDependencyDeclarer interface {
    DeclareTeardownDependency(serviceName string, dependencyNames []string) error
}

type teardownPlanner interface {
    TeardownPlan() []containercontract.TeardownPlanEntry
    TeardownRunsInWaves() bool
    TeardownDeadlineOverrun() exceptioncontract.Context
}

type teardownWalkBudgetReporter interface {
    TeardownWalkBudgetEnded() []string
}

type closedContainerChecker interface {
    IsClosed() bool
}

type bootDeclarationsSealer interface {
    SealBootDeclarations()
}

type bootTeardownIdentitiesSealer interface {
    SealBootTeardownIdentities(onLateCollaborator func(closingServiceName string, holderServiceName string, collaboratorServiceName string))
}
