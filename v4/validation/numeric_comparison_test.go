package validation

import (
    "encoding/json"
    "math"
    "strconv"
    "strings"
    "testing"

    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

func requireSixtyFourBitInt(t *testing.T) {
    t.Helper()

    if 64 != strconv.IntSize {
        t.Skip("an int holds no such bound on this platform")
    }
}

func TestCompareFloat64ToIntBound_IsExactAtEveryMagnitude(t *testing.T) {
    requireSixtyFourBitInt(t)

    cases := []struct {
        name     string
        actual   float64
        bound    int64
        expected int
    }{
        {name: "plain below", actual: 4.5, bound: 5, expected: -1},
        {name: "plain equal", actual: 5, bound: 5, expected: 0},
        {name: "plain above", actual: 5.5, bound: 5, expected: 1},
        {name: "negative fraction below", actual: -2.5, bound: -2, expected: -1},
        {name: "negative fraction above", actual: -2.5, bound: -3, expected: 1},
        /* 9007199254740995 is not representable: float64 rounds it to 9007199254740996 */
        {name: "value adjacent to an unrepresentable bound is above it", actual: 9007199254740996.0, bound: 9007199254740995, expected: 1},
        {name: "value below an unrepresentable bound", actual: 9007199254740992.0, bound: 9007199254740993, expected: -1},
        {name: "positive infinity beats every bound", actual: math.Inf(1), bound: math.MaxInt64, expected: 1},
        {name: "negative infinity loses to every bound", actual: math.Inf(-1), bound: math.MinInt64, expected: -1},
        {name: "the exact minimum of int64", actual: -9223372036854775808.0, bound: math.MinInt64, expected: 0},
        {name: "two to the sixty-third exceeds every int bound", actual: 9223372036854775808.0, bound: math.MaxInt64, expected: 1},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            actual := compareFloat64ToIntBound(testCase.actual, int(testCase.bound))
            if testCase.expected != actual {
                t.Fatalf("expected %d comparing %v to %d, got %d", testCase.expected, testCase.actual, testCase.bound, actual)
            }
        })
    }
}

func TestGreaterThan_JudgesAFloatAgainstTheDeclaredBoundNotTheRoundedOne(t *testing.T) {
    requireSixtyFourBitInt(t)

    declaredBound := int64(9007199254740995)
    constraint := NewGreaterThan(int(declaredBound))

    validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, 9007199254740996.0)
    if nil != validationError {
        t.Fatalf("expected 9007199254740996.0 to pass greaterThan 9007199254740995, got %s", validationError.Error())
    }
}

func TestLessThan_JudgesAFloatAgainstTheDeclaredBoundNotTheRoundedOne(t *testing.T) {
    requireSixtyFourBitInt(t)

    declaredBound := int64(9007199254740993)
    constraint := NewLessThan(int(declaredBound))

    validationError := constraint.Validate(validationcontract.ValidationContext{Field: "field"}, 9007199254740992.0)
    if nil != validationError {
        t.Fatalf("expected 9007199254740992.0 to pass lessThan 9007199254740993, got %s", validationError.Error())
    }
}

func TestGreaterThanAndLessThan_ARefusedNonFiniteFloatStillEncodes(t *testing.T) {
    cases := []struct {
        constraint validationcontract.Constraint
        value      float64
        expected   string
    }{
        {constraint: NewGreaterThan(10), value: math.NaN(), expected: `"actual":"NaN"`},
        {constraint: NewGreaterThan(10), value: math.Inf(-1), expected: `"actual":"-Inf"`},
        {constraint: NewLessThan(10), value: math.Inf(1), expected: `"actual":"+Inf"`},
        {constraint: NewLessThan(10), value: math.NaN(), expected: `"actual":"NaN"`},
        {constraint: NewLessThan(10), value: 12.5, expected: `"actual":12.5`},
    }

    for _, currentCase := range cases {
        validationError := currentCase.constraint.Validate(validationcontract.ValidationContext{Field: "field"}, currentCase.value)
        if nil == validationError {
            t.Fatalf("expected %v refused", currentCase.value)
        }

        encoded, marshalErr := json.Marshal(validationError)
        if nil != marshalErr || false == strings.Contains(string(encoded), currentCase.expected) {
            t.Fatalf("expected %v to encode carrying %s, got %s, %v", currentCase.value, currentCase.expected, encoded, marshalErr)
        }
    }
}
