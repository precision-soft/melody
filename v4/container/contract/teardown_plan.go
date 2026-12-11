package contract

/* TeardownPlanEntry is one service as the teardown will meet it: its node, its wave and the services it is closed before. The door that answers it stays on the concrete container, reached through a type assertion. */
type TeardownPlanEntry struct {
    /* NodeKey is the service as the teardown graph knows it: "service:<name>" for a registration filed under a name, "type:<identity>" for one filed only under its type. */
    NodeKey string
    /* WaveIndex is the wave that closes it, from zero, under the waves. The sequential teardown, ContainerConfig.TeardownSequential, honours every edge but closes in the drain's own order, not by wave. */
    WaveIndex int
    /* Dependencies are the services this one is closed before, in the graph's key space. Empty does not mean unordered: its dependents may still order it. */
    Dependencies []string
    /* SerialGroup is the group, from one, this service closes one after the other with inside its wave, zero for none: services seen holding each other carry no edge but are not unrelated. */
    SerialGroup int
    /* Aliases are the other node keys the same instance is filed under, collapsed onto this entry. */
    Aliases []string
    /* Cycle reports that the service is on a ring the teardown drain could not open. */
    Cycle bool
}
