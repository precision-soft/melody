package cli

/* the flags a scheduler appends to the command line of a command it runs as several instances, which the command declares to read its share of the work */
const (
    /* MaxInstancesFlagName carries the instances' count. */
    MaxInstancesFlagName = "max-instances"
    /* InstanceIndexFlagName carries the instance's index, from 1 to the count. */
    InstanceIndexFlagName = "instance-index"
)
