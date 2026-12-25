package otlp

import (
    "testing"
)

func TestResolveSampler(t *testing.T) {
    cases := []struct {
        name     string
        sampling Sampling
        expected string
    }{
        {name: "left out", sampling: Sampling{}, expected: "AlwaysOnSampler"},
        {name: "a quarter", sampling: SampleRatio(0.25), expected: "TraceIDRatioBased{0.25}"},
        {name: "every trace", sampling: SampleRatio(1), expected: "AlwaysOnSampler"},
        {name: "none", sampling: SampleNone(), expected: "AlwaysOffSampler"},
    }

    for _, testCase := range cases {
        sampler, samplerErr := resolveSampler(testCase.sampling)
        if nil != samplerErr {
            t.Fatalf("%s: unexpected error: %v", testCase.name, samplerErr)
        }

        if testCase.expected != sampler.Description() {
            t.Fatalf("%s: wanted sampler %q, got %q", testCase.name, testCase.expected, sampler.Description())
        }
    }
}
