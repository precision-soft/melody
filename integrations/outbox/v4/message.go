package outbox

/* DefaultTableName is the outbox table a store left unconfigured reads and writes. */
const DefaultTableName = "melody_outbox"

const (
    StatusPending  = "pending"
    StatusInFlight = "inflight"
    StatusSent     = "sent"
    StatusDead     = "dead"
)

/* Pending is a stored outbox row ready to be relayed; see the README. */
type Pending struct {
    Id               int64
    TypeName         string
    Payload          []byte
    Attempts         int
    DeliveryAttempts int
    ClaimToken       string
    Headers          string
    Transport        string
    Table            string
}
