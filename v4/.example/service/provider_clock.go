package service

import (
    nethttp "net/http"
    "strconv"
    "strings"
    "time"
)

/* providerDateResolution is how finely an HTTP date reads the clock that wrote it: whole seconds. */
const providerDateResolution = time.Second

/* providerAgeCeilingSeconds is the largest Age a cache may send, 2^31 seconds (RFC 9111, section 1.2.2). */
const providerAgeCeilingSeconds = 2147483648

/* providerClockReading is the provider's clock read against this one, from one answer. */
type providerClockReading struct {
    Measured    bool
    Offset      time.Duration
    Uncertainty time.Duration
    /* AnsweredAt is the provider's clock when it answered, the latest instant a reading in the answer was taken at. */
    AnsweredAt time.Time
    /* ReceivedAt is this clock when the answer arrived, the same bound on this clock. */
    ReceivedAt time.Time
    /* Date and Age are the two headers as the answer carried them, kept for the refusal that names them. */
    Date string
    Age  string
}

/* readProviderClock honours Age, since a cache keeps the origin's Date on an answer it hands out again. */
func readProviderClock(headers nethttp.Header, sentAt time.Time, receivedAt time.Time) providerClockReading {
    dateValue := strings.TrimSpace(headers.Get("Date"))
    ageValue := strings.TrimSpace(headers.Get("Age"))
    unmeasured := providerClockReading{ReceivedAt: receivedAt, Date: dateValue, Age: ageValue}

    if "" == dateValue {
        return unmeasured
    }

    providerDate, parseErr := nethttp.ParseTime(dateValue)
    if nil != parseErr {
        return unmeasured
    }

    resolution := providerDateResolution
    switch ageSeconds, ageReading := providerAgeSeconds(ageValue); ageReading {
    case providerAgeOverflowed:
        return unmeasured
    case providerAgeRead:
        providerDate = providerDate.Add(time.Duration(ageSeconds) * time.Second)
        resolution = resolution + providerDateResolution
    }

    roundTrip := receivedAt.Sub(sentAt)
    if 0 > roundTrip {
        roundTrip = 0
    }

    /* each half is read at its middle: half the provider's resolution, half the round trip */
    providerAnswer := providerDate.Add(resolution / 2)
    localAnswer := sentAt.Add(roundTrip / 2)
    uncertainty := resolution/2 + roundTrip/2

    offset := providerAnswer.Sub(localAnswer)
    if -uncertainty <= offset && offset <= uncertainty {
        offset = 0
    }

    return providerClockReading{
        Measured:    true,
        Offset:      offset,
        Uncertainty: uncertainty,
        AnsweredAt:  providerDate.Add(resolution),
        ReceivedAt:  receivedAt,
        Date:        dateValue,
        Age:         ageValue,
    }
}

/* exceeds answers whether the offset lies beyond the bound by more than its own uncertainty: an offset inside the bound, or past it by less than that, is not known to be beyond it. */
func (instance providerClockReading) exceeds(bound time.Duration) bool {
    if false == instance.Measured {
        return false
    }

    magnitude := instance.Offset
    if 0 > magnitude {
        magnitude = -magnitude
    }

    return magnitude-instance.Uncertainty > bound
}

/* a reading cannot be taken after it reached this application */
func (instance providerClockReading) onThisClock(providerInstant time.Time) time.Time {
    if false == instance.Measured {
        if false == instance.ReceivedAt.IsZero() && true == providerInstant.After(instance.ReceivedAt) {
            return instance.ReceivedAt
        }

        return providerInstant
    }

    return providerInstant.Add(-instance.Offset)
}

/* providerAgeReading is what an Age header says about the answer's age */
type providerAgeReading int

const (
    /* providerAgeAbsent: no Age, or one that is not delta-seconds; the Date is read alone */
    providerAgeAbsent providerAgeReading = iota
    /* providerAgeRead: an age this clock adds to the Date */
    providerAgeRead
    /* providerAgeOverflowed: a count at the ceiling or past it — older than a cache can say */
    providerAgeOverflowed
)

/* providerAgeSeconds reads an Age as delta-seconds, digits and nothing else; a sign or any other character is ignored like a missing Age. A count at the ceiling or past it, whatever its length, is one overflow verdict. */
func providerAgeSeconds(ageValue string) (int64, providerAgeReading) {
    if "" == ageValue {
        return 0, providerAgeAbsent
    }

    for _, character := range ageValue {
        if '0' > character || '9' < character {
            return 0, providerAgeAbsent
        }
    }

    ageSeconds, parseErr := strconv.ParseInt(ageValue, 10, 64)
    if nil != parseErr || providerAgeCeilingSeconds <= ageSeconds {
        return 0, providerAgeOverflowed
    }

    return ageSeconds, providerAgeRead
}
