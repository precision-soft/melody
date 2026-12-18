package session

import (
    "time"

    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func newPlaceReservation() *placeReservation {
    return &placeReservation{
        expiryById: make(map[string]time.Time),
    }
}

/* placeReservation holds the places rotations handed to ids not saved yet; the storage's lock guards it */
type placeReservation struct {
    expiryById map[string]time.Time
}

/* a removed entry with no expiry holds its place for the retention only, so a rotation never saved cannot hold one for ever */
func (instance *placeReservation) reserve(options sessioncontract.DeleteOptions, removedExpiry time.Time, now time.Time) {
    if "" == options.ReplacedBy {
        return
    }

    expiresAt := removedExpiry
    if true == expiresAt.IsZero() {
        retention, hasRetention := options.Retention.Value()
        if false == hasRetention || 0 >= retention {
            return
        }

        expiresAt = now.Add(retention)
    }

    if false == expiresAt.After(now) {
        return
    }

    instance.expiryById[options.ReplacedBy] = expiresAt
}

func (instance *placeReservation) holds(sessionId string, now time.Time) bool {
    expiresAt, held := instance.expiryById[sessionId]

    return true == held && true == expiresAt.After(now)
}

/* handOn moves the place an id holds to the id a rotation names, or frees it for a delete that names none, keeping its lapse */
func (instance *placeReservation) handOn(sessionId string, replacedBy string, now time.Time) {
    expiresAt, held := instance.expiryById[sessionId]
    if false == held {
        return
    }

    delete(instance.expiryById, sessionId)

    if "" == replacedBy || false == expiresAt.After(now) {
        return
    }

    instance.expiryById[replacedBy] = expiresAt
}

func (instance *placeReservation) release(sessionId string) {
    delete(instance.expiryById, sessionId)
}

func (instance *placeReservation) clear() {
    clear(instance.expiryById)
}

func (instance *placeReservation) count(now time.Time) int {
    for sessionId, expiresAt := range instance.expiryById {
        if false == expiresAt.After(now) {
            delete(instance.expiryById, sessionId)
        }
    }

    return len(instance.expiryById)
}
