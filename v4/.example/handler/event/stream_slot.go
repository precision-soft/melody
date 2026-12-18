package event

import (
    nethttp "net/http"
    "sync"

    "github.com/precision-soft/melody/v4/.example/presenter"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

const (
    /* StreamCapPerUser is the number of event streams one account holds open at once on one process: behind N instances an account holds up to N times as many */
    StreamCapPerUser = 4

    /* StreamCapPerProcess is the number of event streams this process holds open at once, whoever holds them: the hub's MaxSubscribers, its one gate */
    StreamCapPerProcess = 256
)

/* StreamSlots counts the event streams each account holds open on this process: the request budget counts a stream once, at open, while it holds a descriptor for its whole life. */
type StreamSlots struct {
    mutex      sync.Mutex
    perUserCap int
    perUser    map[string]int
}

func NewStreamSlots(perUserCap int) *StreamSlots {
    return &StreamSlots{
        perUserCap: perUserCap,
        perUser:    map[string]int{},
    }
}

/* Acquire takes a slot for the account, or answers false when the account holds its cap. The release it answers gives the slot back once, however many times it is called. */
func (instance *StreamSlots) Acquire(userId string) (func(), bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if instance.perUserCap <= instance.perUser[userId] {
        return nil, false
    }

    instance.perUser[userId] = instance.perUser[userId] + 1

    var releaseOnce sync.Once

    return func() {
        releaseOnce.Do(func() {
            instance.release(userId)
        })
    }, true
}

func (instance *StreamSlots) release(userId string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if 1 >= instance.perUser[userId] {
        delete(instance.perUser, userId)

        return
    }

    instance.perUser[userId] = instance.perUser[userId] - 1
}

/* StreamSlotMiddleware takes a slot before the websocket handler accepts the upgrade, past which a refusal would be discarded, and gives it back when the handler returns. */
func StreamSlotMiddleware(slots *StreamSlots, routeName string) melodyhttpcontract.Middleware {
    return func(next melodyhttpcontract.Handler) melodyhttpcontract.Handler {
        return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
            if routeName != request.RouteName() {
                return next(runtimeInstance, writer, request)
            }

            release, slotTaken := acquireStreamSlot(runtimeInstance, slots)
            if false == slotTaken {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusTooManyRequests, "too many open event streams"), nil
            }
            defer release()

            return next(runtimeInstance, writer, request)
        }
    }
}
