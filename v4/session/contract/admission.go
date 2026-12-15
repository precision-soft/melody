package contract

import (
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* AdmissionLimitRule has no default, so ResolveAdmissionLimit refuses an absent limit. */
func AdmissionLimitRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:              "limit",
        Minimum:           1,
        UnlimitedAdmitted: true,
    }
}

/* ResolveAdmissionLimit answers the entries an account keeps, 0 for no bound. */
func ResolveAdmissionLimit(limit bound.Count) (int, error) {
    if true == limit.IsAbsent() {
        return 0, exception.NewError(
            "the admission limit is required",
            exceptioncontract.Context{
                "field": AdmissionLimitRule().Name,
            },
            nil,
        )
    }

    resolved, err := bound.Resolve(limit, AdmissionLimitRule())
    if nil != err {
        return 0, err
    }

    if true == resolved.Unlimited {
        return 0, nil
    }

    return resolved.Value, nil
}

/* TouchIntervalRule is the reading every storage gives TouchOptions.Interval: zero by default, at least zero, unlimited refused. */
func TouchIntervalRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name: "TouchOptions.Interval",
    }
}

/* ResolveTouchInterval answers the interval TouchOptions.Interval names, zero for an absent one. */
func ResolveTouchInterval(interval bound.Duration) (time.Duration, error) {
    resolved, err := bound.Resolve(interval, TouchIntervalRule())
    if nil != err {
        return 0, err
    }

    return resolved.Value, nil
}
