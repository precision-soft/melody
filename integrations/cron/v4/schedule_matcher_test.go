package cron

import (
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/exception"
)

/* July 15 2026 is a Wednesday (weekday 3); the day-of-week cases below rely on that. */
func TestScheduleMatcher_Matches(t *testing.T) {
    reference := time.Date(2026, time.July, 15, 12, 30, 0, 0, time.UTC)

    cases := []struct {
        name     string
        schedule *Schedule
        at       time.Time
        expected bool
    }{
        {
            name:     "nil schedule is the every-minute wildcard",
            schedule: nil,
            at:       reference,
            expected: true,
        },
        {
            name:     "full wildcard matches any minute",
            schedule: &Schedule{Minute: "*", Hour: "*", DayOfMonth: "*", Month: "*", DayOfWeek: "*"},
            at:       reference,
            expected: true,
        },
        {
            name:     "stepped minute matches an aligned minute",
            schedule: &Schedule{Minute: "*/15"},
            at:       time.Date(2026, time.July, 15, 9, 30, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "stepped minute rejects an unaligned minute",
            schedule: &Schedule{Minute: "*/15"},
            at:       time.Date(2026, time.July, 15, 9, 31, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "minute zero on a six-hour step matches noon",
            schedule: &Schedule{Minute: "0", Hour: "*/6"},
            at:       time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "minute zero on a six-hour step rejects an off-hour",
            schedule: &Schedule{Minute: "0", Hour: "*/6"},
            at:       time.Date(2026, time.July, 15, 5, 0, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "minute range matches inside the range",
            schedule: &Schedule{Minute: "10-12"},
            at:       time.Date(2026, time.July, 15, 8, 11, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "minute range rejects outside the range",
            schedule: &Schedule{Minute: "10-12"},
            at:       time.Date(2026, time.July, 15, 8, 13, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "minute list matches a listed value",
            schedule: &Schedule{Minute: "1,2,5"},
            at:       time.Date(2026, time.July, 15, 8, 5, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "day of month and month match a calendar day",
            schedule: &Schedule{Minute: "0", Hour: "12", DayOfMonth: "15", Month: "7"},
            at:       time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "day of week matches a weekday",
            schedule: &Schedule{Minute: "0", Hour: "12", DayOfWeek: "3"},
            at:       time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "day of week seven is Sunday",
            schedule: &Schedule{Minute: "0", Hour: "12", DayOfWeek: "7"},
            at:       time.Date(2026, time.July, 19, 12, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "restricted day of month and day of week combine with or",
            schedule: &Schedule{Minute: "0", Hour: "12", DayOfMonth: "1", DayOfWeek: "3"},
            at:       time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "restricted day of month still matches on its day",
            schedule: &Schedule{Minute: "0", Hour: "12", DayOfMonth: "1", DayOfWeek: "3"},
            at:       time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "wildcard day of week keeps the day of month as an and",
            schedule: &Schedule{Minute: "0", Hour: "12", DayOfMonth: "1"},
            at:       time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC),
            expected: false,
        },
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            matcher, matcherErr := newScheduleMatcher(testCase.schedule, "")
            if nil != matcherErr {
                t.Fatalf("unexpected parse error: %v", matcherErr)
            }

            if got := matcher.Matches(testCase.at); got != testCase.expected {
                t.Fatalf("Matches(%s) = %t, want %t", testCase.at.Format(time.RFC3339), got, testCase.expected)
            }
        })
    }
}

func TestScheduleMatcher_RejectsMalformedFields(t *testing.T) {
    cases := []struct {
        name     string
        schedule *Schedule
    }{
        {name: "minute out of range", schedule: &Schedule{Minute: "99"}},
        {name: "non-numeric value", schedule: &Schedule{Minute: "a"}},
        {name: "zero step", schedule: &Schedule{Minute: "*/0"}},
        {name: "inverted range", schedule: &Schedule{Minute: "5-2"}},
        {name: "empty list item", schedule: &Schedule{Minute: "1,,2"}},
        {name: "day of month below minimum", schedule: &Schedule{DayOfMonth: "0"}},
        {name: "embedded whitespace in a list", schedule: &Schedule{Minute: "1, 5"}},
        {name: "embedded tab in a range", schedule: &Schedule{Minute: "1\t-5"}},
        {name: "step on a single value", schedule: &Schedule{Minute: "5/2"}},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            _, matcherErr := newScheduleMatcher(testCase.schedule, "")
            if nil == matcherErr {
                t.Fatalf("expected a parse error for %q", testCase.name)
            }
        })
    }
}

func TestScheduleMatcher_AcceptsWellFormedFields(t *testing.T) {
    cases := []struct {
        name     string
        schedule *Schedule
    }{
        {name: "list without whitespace", schedule: &Schedule{Minute: "1,5"}},
        {name: "stepped range", schedule: &Schedule{Minute: "5-59/2"}},
        {name: "stepped wildcard", schedule: &Schedule{Minute: "*/2"}},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            _, matcherErr := newScheduleMatcher(testCase.schedule, "")
            if nil != matcherErr {
                t.Fatalf("unexpected parse error: %v", matcherErr)
            }
        })
    }
}

func TestScheduleMatcher_FixedTimeClassification(t *testing.T) {
    cases := []struct {
        name      string
        schedule  *Schedule
        fixedTime bool
    }{
        {name: "pinned minute and hour", schedule: &Schedule{Minute: "30", Hour: "3"}, fixedTime: true},
        {name: "nil schedule", schedule: nil, fixedTime: false},
        {name: "wildcard minute", schedule: &Schedule{Minute: "*", Hour: "3"}, fixedTime: false},
        {name: "wildcard hour", schedule: &Schedule{Minute: "30", Hour: "*"}, fixedTime: false},
        {name: "blank hour defaults to the wildcard", schedule: &Schedule{Minute: "30"}, fixedTime: false},
        {name: "stepped wildcard minute", schedule: &Schedule{Minute: "*/5", Hour: "3"}, fixedTime: false},
        {name: "stepped wildcard hour", schedule: &Schedule{Minute: "30", Hour: "*/2"}, fixedTime: false},
        {name: "explicit range is not a wildcard", schedule: &Schedule{Minute: "0-59", Hour: "3"}, fixedTime: true},
        {name: "restricted day fields do not affect the class", schedule: &Schedule{Minute: "30", Hour: "3", DayOfMonth: "1", DayOfWeek: "1"}, fixedTime: true},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            for _, dialect := range []RunnerDialect{RunnerDialectCrontab, RunnerDialectKubernetes} {
                matcher, matcherErr := newScheduleMatcher(testCase.schedule, dialect)
                if nil != matcherErr {
                    t.Fatalf("unexpected parse error under the %q dialect: %v", dialect, matcherErr)
                }

                if testCase.fixedTime != matcher.fixedTime() {
                    t.Fatalf("expected fixedTime %v under the %q dialect, got %v", testCase.fixedTime, dialect, matcher.fixedTime())
                }
            }
        })
    }
}

/* calendar facts the day-dialect cases rely on, asserted so the expectations stay self-verifying */
func assertJuly2026Weekdays(t *testing.T) {
    t.Helper()

    expected := map[int]time.Weekday{
        13: time.Monday,
        14: time.Tuesday,
        15: time.Wednesday,
        20: time.Monday,
        21: time.Tuesday,
        27: time.Monday,
    }

    for day, weekday := range expected {
        at := time.Date(2026, time.July, day, 0, 0, 0, 0, time.UTC)
        if weekday != at.Weekday() {
            t.Fatalf("expected 2026-07-%02d to be a %s, got a %s", day, weekday, at.Weekday())
        }
    }
}

func TestScheduleMatcher_DayDialectClassifiesTheSteppedWildcard(t *testing.T) {
    assertJuly2026Weekdays(t)

    schedule := &Schedule{Minute: "0", Hour: "0", DayOfMonth: "*/2", DayOfWeek: "1"}

    cases := []struct {
        name     string
        dialect  RunnerDialect
        at       time.Time
        expected bool
    }{
        {
            name:     "zero-value default matches an odd-numbered Monday",
            dialect:  "",
            at:       time.Date(2026, time.July, 13, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "zero-value default matches a later odd-numbered Monday",
            dialect:  "",
            at:       time.Date(2026, time.July, 27, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "zero-value default rejects an odd-numbered Wednesday",
            dialect:  "",
            at:       time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "zero-value default rejects an even-numbered Monday",
            dialect:  "",
            at:       time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "named crontab dialect matches an odd-numbered Monday",
            dialect:  RunnerDialectCrontab,
            at:       time.Date(2026, time.July, 13, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "named crontab dialect rejects an odd-numbered Wednesday",
            dialect:  RunnerDialectCrontab,
            at:       time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "kubernetes dialect matches an odd-numbered Wednesday",
            dialect:  RunnerDialectKubernetes,
            at:       time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "kubernetes dialect matches an even-numbered Monday",
            dialect:  RunnerDialectKubernetes,
            at:       time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "kubernetes dialect matches an odd-numbered Monday",
            dialect:  RunnerDialectKubernetes,
            at:       time.Date(2026, time.July, 13, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "kubernetes dialect rejects an even-numbered Tuesday",
            dialect:  RunnerDialectKubernetes,
            at:       time.Date(2026, time.July, 14, 0, 0, 0, 0, time.UTC),
            expected: false,
        },
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            matcher, matcherErr := newScheduleMatcher(schedule, testCase.dialect)
            if nil != matcherErr {
                t.Fatalf("unexpected parse error: %v", matcherErr)
            }

            if got := matcher.Matches(testCase.at); got != testCase.expected {
                t.Fatalf("Matches(%s) = %t, want %t", testCase.at.Format(time.RFC3339), got, testCase.expected)
            }
        })
    }
}

func TestScheduleMatcher_PlainWildcardDayFieldsBehaveIdenticallyAcrossDialects(t *testing.T) {
    assertJuly2026Weekdays(t)

    for _, dialect := range []RunnerDialect{RunnerDialectCrontab, RunnerDialectKubernetes} {
        wildcardDayOfMonth, dayOfMonthErr := newScheduleMatcher(&Schedule{Minute: "0", Hour: "0", DayOfMonth: "*", DayOfWeek: "1"}, dialect)
        if nil != dayOfMonthErr {
            t.Fatalf("unexpected parse error under the %q dialect: %v", dialect, dayOfMonthErr)
        }

        if false == wildcardDayOfMonth.Matches(time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC)) {
            t.Fatalf("expected a Monday to match a wildcard day of month under the %q dialect", dialect)
        }

        if true == wildcardDayOfMonth.Matches(time.Date(2026, time.July, 14, 0, 0, 0, 0, time.UTC)) {
            t.Fatalf("expected a Tuesday not to match a Monday-only day of week under the %q dialect", dialect)
        }

        wildcardDayOfWeek, dayOfWeekErr := newScheduleMatcher(&Schedule{Minute: "0", Hour: "0", DayOfMonth: "15", DayOfWeek: "*"}, dialect)
        if nil != dayOfWeekErr {
            t.Fatalf("unexpected parse error under the %q dialect: %v", dialect, dayOfWeekErr)
        }

        if false == wildcardDayOfWeek.Matches(time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC)) {
            t.Fatalf("expected the 15th to match a wildcard day of week under the %q dialect", dialect)
        }

        if true == wildcardDayOfWeek.Matches(time.Date(2026, time.July, 14, 0, 0, 0, 0, time.UTC)) {
            t.Fatalf("expected the 14th not to match a 15th-only day of month under the %q dialect", dialect)
        }
    }
}

func TestScheduleMatcher_TwoRestrictedDayFieldsCombineWithOrInBothDialects(t *testing.T) {
    assertJuly2026Weekdays(t)

    schedule := &Schedule{Minute: "0", Hour: "0", DayOfMonth: "1-15", DayOfWeek: "1"}

    for _, dialect := range []RunnerDialect{RunnerDialectCrontab, RunnerDialectKubernetes} {
        matcher, matcherErr := newScheduleMatcher(schedule, dialect)
        if nil != matcherErr {
            t.Fatalf("unexpected parse error under the %q dialect: %v", dialect, matcherErr)
        }

        if false == matcher.Matches(time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC)) {
            t.Fatalf("expected a Monday outside the day-of-month range to match through the day of week under the %q dialect", dialect)
        }

        if false == matcher.Matches(time.Date(2026, time.July, 14, 0, 0, 0, 0, time.UTC)) {
            t.Fatalf("expected a Tuesday inside the day-of-month range to match through the day of month under the %q dialect", dialect)
        }

        if true == matcher.Matches(time.Date(2026, time.July, 21, 0, 0, 0, 0, time.UTC)) {
            t.Fatalf("expected a Tuesday outside the day-of-month range not to match under the %q dialect", dialect)
        }
    }
}

func TestScheduleMatcher_KubernetesDialectKeepsTheStarBitShapesUnrestricted(t *testing.T) {
    assertJuly2026Weekdays(t)

    cases := []struct {
        name     string
        schedule *Schedule
        at       time.Time
        expected bool
    }{
        {
            name:     "unit-stepped wildcard day of month keeps the and rule on a Monday",
            schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "*/1", DayOfWeek: "1"},
            at:       time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "unit-stepped wildcard day of month keeps the and rule off a Monday",
            schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "*/1", DayOfWeek: "1"},
            at:       time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "list containing the wildcard keeps the and rule on a Monday",
            schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "5,*", DayOfWeek: "1"},
            at:       time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "list containing the wildcard keeps the and rule off a Monday",
            schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "5,*", DayOfWeek: "1"},
            at:       time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "unit-stepped wildcard day of week keeps the and rule on the pinned day",
            schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "15", DayOfWeek: "*/1"},
            at:       time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
        {
            name:     "unit-stepped wildcard day of week keeps the and rule off the pinned day",
            schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "15", DayOfWeek: "*/1"},
            at:       time.Date(2026, time.July, 14, 0, 0, 0, 0, time.UTC),
            expected: false,
        },
        {
            name:     "wide-stepped wildcard day of month stays restricted and combines with or",
            schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "*/2", DayOfWeek: "1"},
            at:       time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC),
            expected: true,
        },
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            matcher, matcherErr := newScheduleMatcher(testCase.schedule, RunnerDialectKubernetes)
            if nil != matcherErr {
                t.Fatalf("unexpected parse error: %v", matcherErr)
            }

            if got := matcher.Matches(testCase.at); got != testCase.expected {
                t.Fatalf("Matches(%s) = %t, want %t", testCase.at.Format(time.RFC3339), got, testCase.expected)
            }
        })
    }
}

func TestScheduleMatcher_KubernetesDialectRejectsDayOfWeekSeven(t *testing.T) {
    schedule := &Schedule{Minute: "0", Hour: "12", DayOfWeek: "7"}

    if _, crontabErr := newScheduleMatcher(schedule, RunnerDialectCrontab); nil != crontabErr {
        t.Fatalf("expected the crontab dialect to keep accepting the Sunday alias 7, got %v", crontabErr)
    }

    if _, kubernetesErr := newScheduleMatcher(schedule, RunnerDialectKubernetes); nil == kubernetesErr {
        t.Fatal("expected the kubernetes dialect to reject day of week 7")
    }
}

func TestScheduleMatcher_RejectsUngeneratableShapes(t *testing.T) {
    cases := []struct {
        name     string
        schedule *Schedule
    }{
        {name: "sign-prefixed single value", schedule: &Schedule{Minute: "+5"}},
        {name: "sign-prefixed range bound", schedule: &Schedule{Minute: "+1-5"}},
        {name: "sign-prefixed step", schedule: &Schedule{Minute: "*/+2"}},
        {name: "no-break space in a list", schedule: &Schedule{Minute: "1,\u00a05"}},
        {name: "vertical tab in a range", schedule: &Schedule{Minute: "1\v-5"}},
        {name: "form feed in a list", schedule: &Schedule{Minute: "1,\f5"}},
        {name: "leading whitespace", schedule: &Schedule{Minute: " 5"}},
        {name: "trailing whitespace", schedule: &Schedule{Minute: "5 "}},
        {name: "trailing tab", schedule: &Schedule{Minute: "5\t"}},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            _, matcherErr := newScheduleMatcher(testCase.schedule, "")
            if nil == matcherErr {
                t.Fatalf("expected a parse error for %q", testCase.name)
            }
        })
    }
}

func TestScheduleMatcher_StepWiderThanTheFieldAdmitsOnlyTheLowValue(t *testing.T) {
    cases := []struct {
        name        string
        minute      string
        matchMinute int
        missMinute  int
    }{
        {name: "step at the field cardinality", minute: "*/60", matchMinute: 0, missMinute: 30},
        {name: "step wider than the field", minute: "*/90", matchMinute: 0, missMinute: 30},
        {name: "huge step over a narrow range", minute: "50-59/9223372036854775800", matchMinute: 50, missMinute: 51},
        {name: "huge step that would overflow the loop", minute: "50-59/9223372036854775807", matchMinute: 50, missMinute: 2},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            matcher, matcherErr := newScheduleMatcher(&Schedule{Minute: testCase.minute}, "")
            if nil != matcherErr {
                t.Fatalf("expected a wide step to be accepted as crond accepts it, got %v", matcherErr)
            }

            if false == matcher.Matches(time.Date(2026, time.July, 15, 9, testCase.matchMinute, 0, 0, time.UTC)) {
                t.Fatalf("expected minute %d to match", testCase.matchMinute)
            }

            if true == matcher.Matches(time.Date(2026, time.July, 15, 9, testCase.missMinute, 0, 0, time.UTC)) {
                t.Fatalf("expected minute %d not to match — a wide step admits only the low value", testCase.missMinute)
            }
        })
    }
}

func TestScheduleMatcher_AcceptedFieldsAreAlwaysGeneratable(t *testing.T) {
    fields := []string{
        "*", "5", "*/15", "*/60", "*/90", "5-10", "5-59/2", "1,5", "0", "59",
        "50-59/9223372036854775800",
    }

    for _, field := range fields {
        t.Run(field, func(t *testing.T) {
            schedule := &Schedule{Minute: field}

            if _, matcherErr := newScheduleMatcher(schedule, ""); nil != matcherErr {
                t.Fatalf("expected the matcher to accept %q, the premise of this row: %v", field, matcherErr)
            }

            generatorErr := ValidateScheduleFields(Entry{Name: "job", Schedule: schedule}, CrontabForbiddenCharacters, RunnerDialectCrontab)
            if nil != generatorErr {
                t.Fatalf("the matcher accepts %q but the generator rejects it, so a schedule that runs in-process cannot be generated: %v", field, generatorErr)
            }
        })
    }
}

func TestScheduleMatcher_SteppedSingleValueIsRejectedByBothHalves(t *testing.T) {
    cases := []struct {
        name     string
        schedule *Schedule
    }{
        {name: "stepped single minute", schedule: &Schedule{Minute: "5/15"}},
        {name: "stepped single hour", schedule: &Schedule{Minute: "0", Hour: "2/6"}},
        {name: "stepped single value inside a list", schedule: &Schedule{Minute: "1,5/15"}},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            if _, matcherErr := newScheduleMatcher(testCase.schedule, ""); nil == matcherErr {
                t.Fatal("the matcher accepted a step on a single value")
            }

            generatorErr := ValidateScheduleFields(Entry{Name: "job", Schedule: testCase.schedule}, CrontabForbiddenCharacters, RunnerDialectCrontab)
            if nil == generatorErr {
                t.Fatal("the generator accepted a step on a single value, so it would emit a schedule the runner refuses to boot on")
            }

            if false == errors.Is(generatorErr, ErrSteppedSingleValue) {
                t.Fatalf("expected ErrSteppedSingleValue, got %v", generatorErr)
            }

            if false == strings.Contains(generatorErr.Error(), "-") {
                t.Fatalf("expected the error to suggest an explicit range, got %v", generatorErr)
            }
        })
    }
}

func TestScheduleMatcher_TheSuggestedExplicitRangeIsAccepted(t *testing.T) {
    schedule := &Schedule{Minute: "5-59/15"}

    matcher, matcherErr := newScheduleMatcher(schedule, "")
    if nil != matcherErr {
        t.Fatalf("expected the explicit range to be accepted by the matcher, got %v", matcherErr)
    }

    if generatorErr := ValidateScheduleFields(Entry{Name: "job", Schedule: schedule}, CrontabForbiddenCharacters, RunnerDialectCrontab); nil != generatorErr {
        t.Fatalf("expected the explicit range to be accepted by the generator, got %v", generatorErr)
    }

    for _, minute := range []int{5, 20, 35, 50} {
        if false == matcher.Matches(time.Date(2026, time.July, 15, 9, minute, 0, 0, time.UTC)) {
            t.Fatalf("expected minute %d to match 5-59/15", minute)
        }
    }

    if true == matcher.Matches(time.Date(2026, time.July, 15, 9, 6, 0, 0, time.UTC)) {
        t.Fatal("expected minute 6 not to match 5-59/15")
    }
}

func TestScheduleMatcher_WhitespaceIsRejectedByBothHalves(t *testing.T) {
    fields := []string{" 5", "5 ", "1, 5", "1,\u00a05", "1\v-5", "1,\f5", "5\t", "1\u20285"}

    for _, field := range fields {
        t.Run(fmt.Sprintf("%q", field), func(t *testing.T) {
            schedule := &Schedule{Minute: field}

            if _, matcherErr := newScheduleMatcher(schedule, ""); nil == matcherErr {
                t.Fatalf("the matcher accepted a field carrying whitespace: %q", field)
            }

            if generatorErr := ValidateScheduleFields(Entry{Name: "job", Schedule: schedule}, CrontabForbiddenCharacters, RunnerDialectCrontab); nil == generatorErr {
                t.Fatalf("the generator accepted a field carrying whitespace, so it would render a crontab crond refuses to parse: %q", field)
            }
        })
    }
}

func TestScheduleMatcher_UnknownDialectIsRejected(t *testing.T) {
    _, matcherErr := newScheduleMatcher(nil, RunnerDialect("solaris"))
    if nil == matcherErr {
        t.Fatal("expected a parse error for an unknown runner dialect")
    }

    if false == errors.Is(matcherErr, ErrUnknownRunnerDialect) {
        t.Fatalf("expected ErrUnknownRunnerDialect, got %v", matcherErr)
    }
}

func TestScheduleMatcher_AcceptsNameTokens(t *testing.T) {
    matcher, matcherErr := newScheduleMatcher(&Schedule{Month: "JAN", DayOfWeek: "mon-fri"}, RunnerDialectCrontab)
    if nil != matcherErr {
        t.Fatalf("expected the named schedule to parse, got %v", matcherErr)
    }

    if false == matcher.Matches(time.Date(2026, time.January, 5, 10, 0, 0, 0, time.UTC)) {
        t.Fatalf("expected a January Monday to match")
    }

    if true == matcher.Matches(time.Date(2026, time.January, 4, 10, 0, 0, 0, time.UTC)) {
        t.Fatalf("expected a January Sunday not to match")
    }

    if true == matcher.Matches(time.Date(2026, time.February, 2, 10, 0, 0, 0, time.UTC)) {
        t.Fatalf("expected a February Monday not to match")
    }
}

func TestScheduleMatcher_RejectsANameGluedToDigits(t *testing.T) {
    if _, matcherErr := newScheduleMatcher(&Schedule{Month: "1jan"}, RunnerDialectCrontab); nil == matcherErr {
        t.Fatalf("expected a name glued to digits to fail the parse instead of folding")
    }

    if _, matcherErr := newScheduleMatcher(&Schedule{DayOfWeek: "*/mon"}, RunnerDialectCrontab); nil == matcherErr {
        t.Fatalf("expected a name in step position to fail the parse instead of folding")
    }
}

func TestScheduleMatcher_KubernetesDialectAcceptsWholeFieldQuestionMark(t *testing.T) {
    for _, schedule := range []*Schedule{
        {Minute: "0", Hour: "3", DayOfMonth: "?"},
        {Minute: "0", Hour: "3", DayOfWeek: "?"},
        {Minute: "0", Hour: "3", DayOfMonth: "?", DayOfWeek: "?"},
    } {
        if _, kubernetesErr := newScheduleMatcher(schedule, RunnerDialectKubernetes); nil != kubernetesErr {
            t.Fatalf("expected the kubernetes dialect to accept the whole-field question mark in %+v, got %v", schedule, kubernetesErr)
        }

        if _, crontabErr := newScheduleMatcher(schedule, RunnerDialectCrontab); nil == crontabErr {
            t.Fatalf("expected the crontab dialect to keep rejecting the question mark in %+v", schedule)
        }

        if _, defaultErr := newScheduleMatcher(schedule, ""); nil == defaultErr {
            t.Fatalf("expected the zero-value dialect to keep rejecting the question mark in %+v", schedule)
        }
    }
}

func TestScheduleMatcher_QuestionMarkStaysWholeFieldAndDayOnly(t *testing.T) {
    for _, schedule := range []*Schedule{
        {Minute: "?"},
        {Hour: "?"},
        {Month: "?"},
        {DayOfWeek: "?,5"},
        {DayOfWeek: "?/2"},
        {DayOfMonth: "?-5"},
    } {
        if _, kubernetesErr := newScheduleMatcher(schedule, RunnerDialectKubernetes); nil == kubernetesErr {
            t.Fatalf("expected %+v to stay rejected under the kubernetes dialect", schedule)
        }
    }
}

func TestScheduleMatcher_QuestionMarkDayFieldIsUnrestricted(t *testing.T) {
    assertJuly2026Weekdays(t)

    dayOfMonthFixed, dayOfMonthErr := newScheduleMatcher(&Schedule{Minute: "0", Hour: "3", DayOfMonth: "15", DayOfWeek: "?"}, RunnerDialectKubernetes)
    if nil != dayOfMonthErr {
        t.Fatalf("unexpected parse error: %v", dayOfMonthErr)
    }

    if false == dayOfMonthFixed.Matches(time.Date(2026, time.July, 15, 3, 0, 0, 0, time.UTC)) {
        t.Fatal("expected the fixed day of month to match with an unrestricted day of week")
    }

    if true == dayOfMonthFixed.Matches(time.Date(2026, time.July, 20, 3, 0, 0, 0, time.UTC)) {
        t.Fatal("expected a Monday outside the fixed day of month not to match: the question mark keeps its star bit, so the day fields combine with and")
    }

    dayOfWeekFixed, dayOfWeekErr := newScheduleMatcher(&Schedule{Minute: "0", Hour: "3", DayOfMonth: "?", DayOfWeek: "1"}, RunnerDialectKubernetes)
    if nil != dayOfWeekErr {
        t.Fatalf("unexpected parse error: %v", dayOfWeekErr)
    }

    if false == dayOfWeekFixed.Matches(time.Date(2026, time.July, 20, 3, 0, 0, 0, time.UTC)) {
        t.Fatal("expected the Monday to match with an unrestricted day of month")
    }

    if true == dayOfWeekFixed.Matches(time.Date(2026, time.July, 15, 3, 0, 0, 0, time.UTC)) {
        t.Fatal("expected a Wednesday not to match when only Monday is named")
    }
}

func TestScheduleMatcher_KubernetesGeneratableDayFieldsAlwaysParse(t *testing.T) {
    for _, schedule := range []*Schedule{
        {DayOfMonth: "?"},
        {DayOfWeek: "?"},
        {DayOfMonth: "?", DayOfWeek: "?"},
        {DayOfMonth: "1,15", DayOfWeek: "?"},
        {DayOfWeek: "mon-fri"},
        {DayOfWeek: "0-6/2"},
    } {
        entry := Entry{Name: "job", Schedule: schedule}

        if generatorErr := ValidateScheduleFields(entry, k8sScheduleForbiddenCharacters, RunnerDialectKubernetes); nil != generatorErr {
            t.Fatalf("expected the generator to accept %+v under the kubernetes dialect, got %v", schedule, generatorErr)
        }

        if _, matcherErr := newScheduleMatcher(schedule, RunnerDialectKubernetes); nil != matcherErr {
            t.Fatalf("the generator accepts %+v under the kubernetes dialect but the matcher rejects it, so the runner would panic at boot: %v", schedule, matcherErr)
        }
    }
}

func TestScheduleMatcher_AcceptsNameTokensUnderTheKubernetesDialect(t *testing.T) {
    schedule := &Schedule{Minute: "0", Hour: "12", Month: "jan-dec", DayOfWeek: "mon-fri"}

    if _, matcherErr := newScheduleMatcher(schedule, RunnerDialectKubernetes); nil != matcherErr {
        t.Fatalf("expected the named schedule to parse under the kubernetes dialect, got %v", matcherErr)
    }

    saturday := &Schedule{Minute: "0", Hour: "12", DayOfWeek: "sun-sat"}
    if _, matcherErr := newScheduleMatcher(saturday, RunnerDialectKubernetes); nil != matcherErr {
        t.Fatalf("expected sun-sat to fold onto 0-6 inside the kubernetes ceiling, got %v", matcherErr)
    }
}

func TestNewScheduleMatcher_TheRefusalNamesTheFieldTheBoundsAndTheDialect(t *testing.T) {
    _, matcherErr := newScheduleMatcher(&Schedule{DayOfWeek: "7"}, RunnerDialectKubernetes)
    if nil == matcherErr {
        t.Fatal("expected the kubernetes dialect to refuse a day of week of 7")
    }

    var melodyErr *exception.Error
    if false == errors.As(matcherErr, &melodyErr) {
        t.Fatalf("expected a melody error, got %T", matcherErr)
    }

    errorContext := melodyErr.Context()

    if "DayOfWeek" != errorContext["field"] {
        t.Fatalf("expected the failing field named, got %v", errorContext["field"])
    }

    if dayOfWeekMaximumKubernetes != errorContext["maximum"] {
        t.Fatalf("expected the bound the value was judged against, got %v", errorContext["maximum"])
    }

    if string(RunnerDialectKubernetes) != errorContext["dialect"] {
        t.Fatalf("expected the dialect that chose the bound, got %v", errorContext["dialect"])
    }

    if _, crontabErr := newScheduleMatcher(&Schedule{DayOfWeek: "7"}, RunnerDialectCrontab); nil != crontabErr {
        t.Fatalf("expected the same expression to stay legal under the crontab dialect, got %v", crontabErr)
    }
}

func TestParseCronField_ARefusalWithoutADialectNamesNoDialect(t *testing.T) {
    _, parseErr := parseCronField("99", cronFieldBounds{name: "Minute", minimum: minuteMinimum, maximum: minuteMaximum})
    if nil == parseErr {
        t.Fatal("expected the out-of-range minute to be refused")
    }

    var melodyErr *exception.Error
    if false == errors.As(parseErr, &melodyErr) {
        t.Fatalf("expected a melody error, got %T", parseErr)
    }

    if _, exists := melodyErr.Context()["dialect"]; true == exists {
        t.Fatalf("expected no dialect where none chose the bounds, got %v", melodyErr.Context())
    }

    if "Minute" != melodyErr.Context()["field"] {
        t.Fatalf("expected the field named even without a dialect, got %v", melodyErr.Context())
    }
}
