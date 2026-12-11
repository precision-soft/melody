package contract

import "time"

/* Clock abstracts the current time and the creation of tickers and timers; see .documentation/package/CLOCK.md. */
type Clock interface {
    Now() time.Time

    NewTicker(interval time.Duration) Ticker

    /* NewTimer answers a timer that fires once after the duration; a duration of zero or less fires at once, as time.NewTimer. */
    NewTimer(duration time.Duration) Timer
}

/* Timer is what NewTimer answers; Stop and Reset answer as time.Timer's do. */
type Timer interface {
    Channel() <-chan time.Time

    Stop() bool

    Reset(duration time.Duration) bool
}
