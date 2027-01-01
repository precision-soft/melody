package validation

import (
    "errors"
    "regexp"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

const (
    ConstraintRegex                    = "regex"
    ConstraintRegexErrorMismatch       = "regexMismatch"
    ConstraintRegexErrorInvalidPattern = "invalidPattern"
)

/* the empty pattern would match every string, so it is refused rather than armed */
var errEmptyRegexPattern = errors.New("the empty pattern matches every string; a pattern meant to match everything says so explicitly")

/* NewRegex keeps a pattern that does not compile as the constraint's error, failing closed where it is used. */
func NewRegex(pattern string) *Regex {
    if "" == pattern {
        return &Regex{
            pattern: pattern,
            err:     errEmptyRegexPattern,
        }
    }

    compiled, err := regexp.Compile(pattern)

    return &Regex{
        pattern:  pattern,
        compiled: compiled,
        err:      err,
    }
}

type Regex struct {
    pattern  string
    compiled *regexp.Regexp
    err      error
}

func (instance *Regex) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    if nil == value {
        return nil
    }

    resolved, ok := dereferenceValue(value)
    if false == ok {
        return nil
    }

    stringValue, isString := resolved.(string)
    if false == isString {
        if nil != instance.err {
            return NewValidationError(validationContext.Field, "invalid validation pattern", ConstraintRegexErrorInvalidPattern, nil)
        }

        return NewValidationError(validationContext.Field, "value must be a string", ConstraintRegexErrorMismatch, nil)
    }

    if "" == stringValue {
        return nil
    }

    if nil != instance.err || nil == instance.compiled {
        return NewValidationError(validationContext.Field, "invalid validation pattern", ConstraintRegexErrorInvalidPattern, nil)
    }

    if false == instance.compiled.MatchString(stringValue) {
        return NewValidationError(validationContext.Field, "this field does not match the required pattern", ConstraintRegexErrorMismatch, nil)
    }

    return nil
}

func (instance *Regex) Pattern() string {
    return instance.pattern
}

func (instance *Regex) Compiled() *regexp.Regexp {
    return instance.compiled
}

func (instance *Regex) Error() error {
    return instance.err
}

/* DeclarationError answers why the pattern does not compile, nil for a sound one. */
func (instance *Regex) DeclarationError() error {
    return instance.err
}

func (instance *Regex) WithParameters(parameters map[string]string) (validationcontract.Constraint, error) {
    if refusal := refuseUnreadParameters(ConstraintRegex, parameters, []string{"pattern", "value"}); nil != refusal {
        return nil, refusal
    }

    /* both spellings at once would leave one unread */
    if _, hasPattern := parameters["pattern"]; true == hasPattern {
        if _, hasValue := parameters["value"]; true == hasValue {
            return nil, exception.NewError(
                "regex constraint takes a pattern or a value parameter, not both",
                exceptioncontract.Context{
                    "parameters": parameters,
                },
                nil,
            )
        }
    }

    patternString, exists := parameters["pattern"]
    if false == exists {
        patternString, exists = parameters["value"]
    }

    if false == exists {
        return nil, exception.NewError(
            "regex constraint requires a pattern or value parameter",
            exceptioncontract.Context{
                "parameters": parameters,
            },
            nil,
        )
    }

    /* a tag spelled regex= is refused at the tag door as a declaration error, the reason on errEmptyRegexPattern */
    if "" == patternString {
        return nil, exception.NewError(
            "regex constraint requires a non-empty pattern",
            exceptioncontract.Context{
                "parameters": parameters,
            },
            nil,
        )
    }

    return NewRegex(patternString), nil
}

var _ validationcontract.Constraint = (*Regex)(nil)
var _ validationcontract.ParameterizedConstraint = (*Regex)(nil)
var _ validationcontract.DeclarationReporter = (*Regex)(nil)
