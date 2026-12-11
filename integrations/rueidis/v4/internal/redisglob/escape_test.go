package redisglob

import (
    "testing"
)

func TestEscape(t *testing.T) {
    cases := []struct {
        name     string
        input    string
        expected string
    }{
        {name: "default prefixes are glob-safe and unchanged", input: "{melody:token}:user:", expected: "{melody:token}:user:"},
        {name: "square brackets escaped", input: "{app[eu]}:user:", expected: `{app\[eu\]}:user:`},
        {name: "star and question mark escaped", input: "{a*b?c}:user:", expected: `{a\*b\?c}:user:`},
        {name: "backslash escaped", input: `{back\slash}:user:`, expected: `{back\\slash}:user:`},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            if result := Escape(testCase.input); testCase.expected != result {
                t.Fatalf("Escape(%q) = %q, want %q (an unescaped glob metacharacter in a literal prefix makes SCAN MATCH miss or over-match keys)", testCase.input, result, testCase.expected)
            }
        })
    }
}
