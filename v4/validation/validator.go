package validation

import (
    "encoding/json"
    goerrors "errors"
    "fmt"
    "reflect"
    "sort"
    "strconv"
    "strings"
    "sync"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

/* maxNestedValidationDepth is the default of ValidatorConfig.MaxNestingDepth, which bounds the recursive descent so a deeply nested payload cannot overflow the stack; reaching it is a validation error, never a pass, since the tags below were not enforced. */
const maxNestedValidationDepth = 64

/* maxNestingDepthCeiling is the ceiling of ValidatorConfig.MaxNestingDepth, the nesting encoding/json itself decodes, so a deeper walk is never one a decoded body reaches and the stack stays bounded. */
const maxNestingDepthCeiling = 10000

/* maxRenderedMapKeyLength is the default of ValidatorConfig.MaxRenderedMapKeyLength, which bounds the bytes of a map key an error path spells. A key is chosen by the client and sits in the path of every element beneath it, so an unbounded key puts a full copy of itself into every rule's field name and every recorded error. 128 bytes keeps whole every key an application ordinarily indexes by (a UUID, a 64-byte hex digest, a slug, a header or locale name), and bounds n errors under a longer key at n times the bound. */
const maxRenderedMapKeyLength = 128

/* maxValidationErrors is the default of ValidatorConfig.MaxErrors, which bounds the errors one Validate call collects. A client chooses how many elements a body holds, so the walk stops at the first error past the bound and the answer closes with one entry of the code ErrorLimitExceededCode instead. */
const maxValidationErrors = 1000

/* maxRenderedPathLength is the default of ValidatorConfig.MaxRenderedPathLength, which bounds the bytes of the path one entry spells. A client chooses how deep a body nests and how long its keys are, so a longer path is cut at its head and closed there by truncatedPathMarker: the tail keeps the member nearest the error, the useful end. 256 bytes keeps whole every path an application ordinarily validates, two keys of maxRenderedMapKeyLength included. */
const maxRenderedPathLength = 256

/* maxValidationAnswerBytes is the default of ValidatorConfig.MaxAnswerBytes, which bounds the bytes one answer spells in its paths and messages, so an answer and its log record keep a fixed ceiling whatever the document and whatever a constraint of the application answers; an ordinary answer, even one cut at maxValidationErrors, stays under it. */
const maxValidationAnswerBytes = 512 << 10

/* ErrorLimitExceededCode is the code of the entry that closes an answer cut at maxValidationErrors or at maxValidationAnswerBytes. */
const ErrorLimitExceededCode = "errorLimitExceeded"

/* truncatedMapKeyMarker closes a map key cut at ValidatorConfig.MaxRenderedMapKeyLength, so the field name shows that the key is cut. */
const truncatedMapKeyMarker = "...(truncated)"

/* truncatedPathMarker opens a path cut at its head, so the field name shows that the path is cut. */
const truncatedPathMarker = "...(truncated)"

/* validationPath is one segment of the path the walk stands at, linked to its parent, so a descent costs only its own segment and the whole path is spelled only when a rule or an error needs it. The nil path is the root, spelled "". */
type validationPath struct {
    parent    *validationPath
    separator string
    segment   string
    length    int
}

/* member descends into a named field: the name alone at the root, the name after a dot below it. */
func (instance *validationPath) member(name string) *validationPath {
    if nil == instance {
        return &validationPath{segment: name, length: len(name)}
    }

    return &validationPath{parent: instance, separator: ".", segment: name, length: instance.length + 1 + len(name)}
}

/* element descends into the element of a sequence at the index. */
func (instance *validationPath) element(index int) *validationPath {
    return instance.bracketed(strconv.Itoa(index))
}

/* entry descends into the value of a map under the key, spelled as %v spells it and cut at maxKeyLength bytes. */
func (instance *validationPath) entry(key reflect.Value, maxKeyLength int) *validationPath {
    return instance.bracketed(renderedMapKey(key, maxKeyLength))
}

func (instance *validationPath) bracketed(inner string) *validationPath {
    segment := "[" + inner + "]"

    parentLength := 0
    if nil != instance {
        parentLength = instance.length
    }

    return &validationPath{parent: instance, segment: segment, length: parentLength + len(segment)}
}

/* String spells the whole path, walking the parents once into a buffer of the known length. */
func (instance *validationPath) String() string {
    if nil == instance {
        return ""
    }

    buffer := make([]byte, instance.length)
    position := instance.length
    for node := instance; nil != node; node = node.parent {
        position = position - len(node.segment)
        copy(buffer[position:], node.segment)

        position = position - len(node.separator)
        copy(buffer[position:], node.separator)
    }

    return string(buffer)
}

/* renderedMapKey spells a map key as %v does, cut on a rune boundary at maxLength bytes and closed by truncatedMapKeyMarker when longer. */
func renderedMapKey(key reflect.Value, maxLength int) string {
    text := fmt.Sprintf("%v", key.Interface())
    if maxLength >= len(text) {
        return text
    }

    cut := maxLength
    for 0 < cut && false == utf8.RuneStart(text[cut]) {
        cut = cut - 1
    }

    return text[:cut] + truncatedMapKeyMarker
}

/* boundedPath keeps the tail of a path longer than the limit, cut on a rune boundary and opened by truncatedPathMarker. */
func boundedPath(path string, limit int) string {
    if limit >= len(path) {
        return path
    }

    cut := len(path) - limit
    for cut < len(path) && false == utf8.RuneStart(path[cut]) {
        cut = cut + 1
    }

    return truncatedPathMarker + path[cut:]
}

/* cyclicReference identifies a pointer on the current descent path, so a reference cycle is validated once and then short-circuited. The set is path-scoped, since only an ancestor on the path closes a cycle; a shared non-cyclic pointer is validated under every path, which the memo of validationWalk keeps affordable. */
type cyclicReference struct {
    pointer   uintptr
    valueType reflect.Type
}

/* validationMemoKey identifies one walk of a pointer: the pointer, its type and its depth, since the depth cap answers differently at different depths. */
type validationMemoKey struct {
    pointer   uintptr
    valueType reflect.Type
    depth     int
}

/* memoizedValidationError is one error of a memoized walk. An error under the walked path is kept relative to it and re-prefixed under any later path; an error a constraint answered under a field of its own is kept verbatim. An error of a constraint's own type is not memoized (see remember). */
type memoizedValidationError struct {
    verbatim      validationcontract.ValidationError
    relativeField string
    message       string
    code          string
    context       map[string]any
}

/* validationLimits are the bounds of one answer: the errors it holds, the bytes of the path one entry spells, and the bytes its paths and messages spell together. */
type validationLimits struct {
    maxErrors               int
    maxRenderedPathLength   int
    maxAnswerBytes          int
    maxNestingDepth         int
    maxRenderedMapKeyLength int
}

func defaultValidationLimits() validationLimits {
    return validationLimits{
        maxErrors:               maxValidationErrors,
        maxRenderedPathLength:   maxRenderedPathLength,
        maxAnswerBytes:          maxValidationAnswerBytes,
        maxNestingDepth:         maxNestedValidationDepth,
        maxRenderedMapKeyLength: maxRenderedMapKeyLength,
    }
}

/* validationWalk is the state of one Validate call: the path-scoped set that closes reference cycles, the whole-call memo that answers a pointer already walked at the same depth with its first walk's errors, re-spelled under the new path, and the count of the errors and of the bytes the answer holds, which stops the walk at the first error past either bound. A walk cut short by an ancestor memoizes only what it saw; the ancestor's errors are reported under its own path. The paths stay whole during the walk, which the memo re-spells; they are cut once the answer is complete. */
type validationWalk struct {
    runtime       containercontract.Runtime
    limits        validationLimits
    onPath        map[cyclicReference]bool
    memo          map[validationMemoKey][]memoizedValidationError
    errorCount    int
    answerBytes   int
    exceeded      bool
    exceededBytes bool
}

func newValidationWalk(runtimeInstance containercontract.Runtime, limits validationLimits) *validationWalk {
    return &validationWalk{
        runtime: runtimeInstance,
        limits:  limits,
        onPath: make(map[cyclicReference]bool),
        memo:   make(map[validationMemoKey][]memoizedValidationError),
    }
}

/* admit counts the errors a rule, the depth cut or the memo produced into the answer, keeping those within the bounds; the first one past either marks the walk exceeded, after which nothing further is walked. */
func (instance *validationWalk) admit(errors ValidationErrors) ValidationErrors {
    for index, validationError := range errors {
        if instance.limits.maxErrors <= instance.errorCount {
            instance.exceeded = true

            return errors[:index]
        }

        entryBytes := instance.entryBytes(validationError)
        if instance.limits.maxAnswerBytes < instance.answerBytes+entryBytes {
            instance.exceeded = true
            instance.exceededBytes = true

            return errors[:index]
        }

        instance.errorCount = instance.errorCount + 1
        instance.answerBytes = instance.answerBytes + entryBytes
    }

    return errors
}

/* entryBytes is what one entry spells in the answer: its path as the answer will cut it and its message. A constraint's own error type keeps its path whole, so it is counted whole. */
func (instance *validationWalk) entryBytes(validationError validationcontract.ValidationError) int {
    fieldBytes := len(validationError.Field())

    if _, ownType := validationError.(*ValidationError); true == ownType && instance.limits.maxRenderedPathLength < fieldBytes {
        fieldBytes = instance.limits.maxRenderedPathLength + len(truncatedPathMarker)
    }

    return fieldBytes + len(validationError.Message())
}

/* remember files the errors of a finished walk under the key, each relative to the walked path. A walk that produced an error of a constraint's own type is not filed, since re-spelling would change that type, so such a node is walked again per path. */
func (instance *validationWalk) remember(key validationMemoKey, walkedPath *validationPath, errors ValidationErrors) {
    memoized := make([]memoizedValidationError, 0, len(errors))

    path := ""
    if 0 < len(errors) {
        path = walkedPath.String()
    }

    for _, validationError := range errors {
        if _, ownType := validationError.(*ValidationError); false == ownType {
            return
        }

        if false == fieldLiesUnderPath(validationError.Field(), path) {
            memoized = append(memoized, memoizedValidationError{verbatim: validationError})

            continue
        }

        memoized = append(memoized, memoizedValidationError{
            relativeField: strings.TrimPrefix(validationError.Field(), path),
            message:       validationError.Message(),
            code:          validationError.Code(),
            context:       validationError.Context(),
        })
    }

    instance.memo[key] = memoized
}

/* fieldLiesUnderPath asks whether a field is the walked path or a member (`.`) or element (`[`) of it, not merely a string that begins with the path's text. */
func fieldLiesUnderPath(field string, path string) bool {
    if field == path {
        return true
    }

    return strings.HasPrefix(field, path+".") || strings.HasPrefix(field, path+"[")
}

/* recall answers a memoized walk under a new path, or reports that the key was never walked. */
func (instance *validationWalk) recall(key validationMemoKey, walkedPath *validationPath) (ValidationErrors, bool) {
    memoized, exists := instance.memo[key]
    if false == exists {
        return nil, false
    }

    path := ""
    if 0 < len(memoized) {
        path = walkedPath.String()
    }

    var errors ValidationErrors
    for _, memoizedError := range memoized {
        if nil != memoizedError.verbatim {
            errors = append(errors, memoizedError.verbatim)

            continue
        }

        errors = append(errors, NewValidationError(
            path+memoizedError.relativeField,
            memoizedError.message,
            memoizedError.code,
            memoizedError.context,
        ))
    }

    return errors, true
}

/* ValidatorConfig bounds one Validate answer, which a client shapes through the body it sends; the zero value is the framework's. The answer past MaxErrors or MaxAnswerBytes closes with one entry of the code errorLimitExceeded. Every field is at least 1 and refuses unlimited, since each bounds what a client chooses. */
type ValidatorConfig struct {
    /* MaxErrors is how many entries one answer holds; 1000 when left out. */
    MaxErrors bound.Count

    /* MaxRenderedPathLength is the bytes of the path one entry spells, cut at its head past it; 256 when left out. */
    MaxRenderedPathLength bound.Count

    /* MaxAnswerBytes is the bytes an answer's paths and messages spell together; 512 KiB when left out. */
    MaxAnswerBytes bound.Count

    /* MaxNestingDepth is how deep the walk descends before the rest is one validation error, never a pass; 64 when left out, at most 10000, the nesting encoding/json decodes. */
    MaxNestingDepth bound.Count

    /* MaxRenderedMapKeyLength is the bytes of a map key an error path spells, cut past it; 128 when left out. */
    MaxRenderedMapKeyLength bound.Count
}

var validatorMaxErrorsRule = bound.Rule[int]{
    Name:    "ValidatorConfig.MaxErrors",
    Default: maxValidationErrors,
    Minimum: 1,
}

var validatorMaxRenderedPathLengthRule = bound.Rule[int]{
    Name:    "ValidatorConfig.MaxRenderedPathLength",
    Default: maxRenderedPathLength,
    Minimum: 1,
}

var validatorMaxAnswerBytesRule = bound.Rule[int]{
    Name:    "ValidatorConfig.MaxAnswerBytes",
    Default: maxValidationAnswerBytes,
    Minimum: 1,
}

var validatorMaxNestingDepthRule = bound.Rule[int]{
    Name:    "ValidatorConfig.MaxNestingDepth",
    Default: maxNestedValidationDepth,
    Minimum: 1,
    Maximum: maxNestingDepthCeiling,
}

var validatorMaxRenderedMapKeyLengthRule = bound.Rule[int]{
    Name:    "ValidatorConfig.MaxRenderedMapKeyLength",
    Default: maxRenderedMapKeyLength,
    Minimum: 1,
}

func resolveValidatorLimit(limit bound.Count, rule bound.Rule[int]) int {
    resolved, resolveErr := bound.Resolve(limit, rule)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return resolved.Value
}

/* NewValidator builds a validator with the framework's constraints registered, refusing a config field outside its rule by name. */
func NewValidator(config ValidatorConfig) *Validator {
    resolved := validationLimits{
        maxErrors:               resolveValidatorLimit(config.MaxErrors, validatorMaxErrorsRule),
        maxRenderedPathLength:   resolveValidatorLimit(config.MaxRenderedPathLength, validatorMaxRenderedPathLengthRule),
        maxAnswerBytes:          resolveValidatorLimit(config.MaxAnswerBytes, validatorMaxAnswerBytesRule),
        maxNestingDepth:         resolveValidatorLimit(config.MaxNestingDepth, validatorMaxNestingDepthRule),
        maxRenderedMapKeyLength: resolveValidatorLimit(config.MaxRenderedMapKeyLength, validatorMaxRenderedMapKeyLengthRule),
    }

    validator := &Validator{
        limits: resolved,
    }

    validator.initializeConstraints()

    return validator
}

/* initializeConstraints fills the registry with the framework's constraints once, from NewValidator or the first use of a Validator built as a zero value */
func (instance *Validator) initializeConstraints() {
    instance.constraintsOnce.Do(func() {
        instance.mutex.Lock()
        defer instance.mutex.Unlock()

        instance.constraints = map[string]validationcontract.Constraint{
            ConstraintNotBlank:     &NotBlank{},
            ConstraintEmail:        &Email{},
            ConstraintMinLength:    &MinLength{},
            ConstraintMaxLength:    &MaxLength{},
            ConstraintRegex:        &Regex{},
            ConstraintNumeric:      &Numeric{},
            ConstraintAlpha:        &Alpha{},
            ConstraintAlphanumeric: &Alphanumeric{},
            ConstraintGreaterThan:  &GreaterThan{},
            ConstraintLessThan:     &LessThan{},
            ConstraintNotEmpty:     NewNotEmpty(),
        }
    })
}

/* Validator holds the registry of named constraints and the constraints a parameterized rule built. The registry is read and written under mutex, so a constraint registered while values are validated is safe; the built constraints are kept in a sync.Map whose entries never go stale, since a registered name never changes constraint. */
type Validator struct {
    mutex           sync.RWMutex
    constraintsOnce sync.Once
    constraints     map[string]validationcontract.Constraint

    /* the constraint a parameterized rule resolves to, keyed by rule name and parameters, so a regex is not recompiled per value; a registered name never changes constraint, so an entry never goes stale */
    constructedConstraints sync.Map

    limits validationLimits
}

type constructedConstraint struct {
    constraint   validationcontract.Constraint
    ok           bool
    refusalCause string
}

func (instance *Validator) RegisterConstraint(name string, constraint validationcontract.Constraint) {
    if "" == name {
        exception.Panic(exception.NewError("constraint name is empty", nil, nil))
    }

    trimmedName := strings.TrimSpace(name)
    if name != trimmedName {
        exception.Panic(
            exception.NewError(
                "constraint name must not contain leading or trailing whitespace",
                exceptioncontract.Context{
                    "name": name,
                },
                nil,
            ),
        )
    }

    if true == exception.IsNil(constraint) {
        exception.Panic(
            exception.NewError(
                "constraint instance is nil",
                exceptioncontract.Context{
                    "name": name,
                },
                nil,
            ),
        )
    }

    instance.initializeConstraints()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    _, exists := instance.constraints[name]
    if true == exists {
        exception.Panic(
            exception.NewError(
                "constraint already registered",
                exceptioncontract.Context{
                    "name": name,
                },
                nil,
            ),
        )
    }

    instance.constraints[name] = constraint
}

/* validationOwnerOf answers the struct as a value a constraint is handed as its owner, nil for one reached through an unexported field, whose value cannot be handed on. */
func validationOwnerOf(value reflect.Value) any {
    if false == value.IsValid() || false == value.CanInterface() {
        return nil
    }

    return value.Interface()
}

/* validationLimits answers the limits the validator was built with; a Validator built as a zero value takes the defaults. */
func (instance *Validator) validationLimits() validationLimits {
    if 0 == instance.limits.maxErrors {
        return defaultValidationLimits()
    }

    return instance.limits
}

/* ValidateOptions is what one Validate declares beside its data; it has no field yet, so that one can be added after the tag where a parameter could not. */
type ValidateOptions struct{}

/* Validate judges the data under the runtime, which every constraint is handed; a nil runtime, a typed nil and one carrying no context are refused. */
func (instance *Validator) Validate(runtimeInstance containercontract.Runtime, data any, _ ValidateOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "validation.Validator.Validate"); nil != nilErr {
        return nilErr
    }

    errors := instance.validateInternal(runtimeInstance, data)

    if 0 == len(errors) {
        return nil
    }

    return errors
}

func (instance *Validator) validateInternal(runtimeInstance containercontract.Runtime, data any) ValidationErrors {
    if nil == data {
        return nil
    }

    walk := newValidationWalk(runtimeInstance, instance.validationLimits())

    errors := instance.validateReflected(reflect.ValueOf(data), nil, 0, walk)

    for index, validationError := range errors {
        ownError, ownType := validationError.(*ValidationError)
        if false == ownType || len(ownError.field) <= walk.limits.maxRenderedPathLength {
            continue
        }

        errors[index] = NewValidationError(boundedPath(ownError.field, walk.limits.maxRenderedPathLength), ownError.message, ownError.code, ownError.context)
    }

    /* the closing entry tells the client the answer is cut, which the count alone cannot: an answer of exactly the maximum number of entries is complete */
    if true == walk.exceeded {
        message := "validation stopped after the maximum number of errors"
        if true == walk.exceededBytes {
            message = "validation stopped after the maximum size of the answer"
        }

        errors = append(errors, NewValidationError(
            "",
            message,
            ErrorLimitExceededCode,
            map[string]any{
                "maxErrors":      walk.limits.maxErrors,
                "maxAnswerBytes": walk.limits.maxAnswerBytes,
            },
        ))
    }

    return errors
}

/* validateReflected drives the recursive cascade: it unwraps pointers and interfaces, skips nil and on-path references, answers a pointer already walked at this depth from the memo, and dispatches structs, slices, arrays and maps to their walkers. A scalar leaf falls through, its tag belonging to the owning struct. */
func (instance *Validator) validateReflected(value reflect.Value, path *validationPath, depth int, walk *validationWalk) ValidationErrors {
    var errors ValidationErrors

    if false == value.IsValid() || true == walk.exceeded {
        return errors
    }

    /* the cut runs ahead of the kind switch, since value.Type() is unreadable on an invalid value; a null or empty member holds nothing the cut could truncate, so it is never reported */
    if true == holdsNoValidationMember(value) {
        return errors
    }

    if walk.limits.maxNestingDepth < depth {
        if false == typeCanCarryValidationTag(value.Type()) {
            return errors
        }

        return walk.admit(ValidationErrors{nestingDepthExceededError(path, walk.limits.maxNestingDepth)})
    }

    switch value.Kind() {
    case reflect.Interface:
        if true == value.IsNil() {
            return errors
        }

        return instance.validateReflected(value.Elem(), path, depth+1, walk)
    case reflect.Ptr:
        if true == value.IsNil() {
            return errors
        }

        reference := cyclicReference{pointer: value.Pointer(), valueType: value.Type()}
        if true == walk.onPath[reference] {
            return errors
        }

        /* the memo is read before the walk and written after it; a pointer on the path never reaches it, so the set above still closes a cycle */
        memoKey := validationMemoKey{pointer: reference.pointer, valueType: reference.valueType, depth: depth}
        if recalled, walked := walk.recall(memoKey, path); true == walked {
            return append(errors, walk.admit(recalled)...)
        }

        walk.onPath[reference] = true

        walked := instance.validateReflected(value.Elem(), path, depth+1, walk)

        delete(walk.onPath, reference)

        /* a walk the error budget cut short is not a complete walk of the pointer, so it is never answered from the memo */
        if false == walk.exceeded {
            walk.remember(memoKey, path, walked)
        }

        return append(errors, walked...)
    case reflect.Struct:
        return instance.validateStruct(value, path, depth, walk)
    case reflect.Slice, reflect.Array:
        return instance.validateSequence(value, path, depth, walk)
    case reflect.Map:
        return instance.validateMap(value, path, depth, walk)
    default:
        return errors
    }
}

/* nestingDepthExceededError is the entry of the depth cut under the path of the truncated member, or of the sequence or map whose members it truncated. */
func nestingDepthExceededError(path *validationPath, maxDepth int) *ValidationError {
    return NewValidationError(
        path.String(),
        "this field is nested deeper than validation allows",
        ErrorNestingDepthExceeded,
        map[string]any{
            "maxDepth": maxDepth,
        },
    )
}

/* memberReachesTheCut reports whether walking a member at the depth would end in an entry of the depth cut: it unwraps interfaces and pointers as validateReflected does, each a level deeper, and asks the cut's own question once past the walk's nesting depth. A sequence or a map then reports the cut once under its own path, since the client chooses how many members it holds. */
func memberReachesTheCut(value reflect.Value, depth int, walk *validationWalk) bool {
    for {
        if false == value.IsValid() || true == holdsNoValidationMember(value) {
            return false
        }

        if walk.limits.maxNestingDepth < depth {
            return typeCanCarryValidationTag(value.Type())
        }

        if reflect.Interface != value.Kind() && reflect.Ptr != value.Kind() {
            return false
        }

        /* a pointer on the descent path is short-circuited by the walk, so it reports nothing */
        if reflect.Ptr == value.Kind() && true == walk.onPath[cyclicReference{pointer: value.Pointer(), valueType: value.Type()}] {
            return false
        }

        value = value.Elem()
        depth = depth + 1
    }
}

func holdsNoValidationMember(value reflect.Value) bool {
    switch value.Kind() {
    case reflect.Ptr, reflect.Interface:
        return value.IsNil()
    case reflect.Slice, reflect.Map:
        /* the length, not the nil header: an empty slice or map truncates as little as a null one */
        return 0 == value.Len()
    default:
        return false
    }
}

/* nestedTagBearingTypeCache memoizes typeCanCarryValidationTag: the answer is a property of the type alone, and the set of types a program validates is fixed when it is compiled. */
var nestedTagBearingTypeCache sync.Map

/* typeCanCarryValidationTag reports whether a validate tag is declared at or below targetType, so the depth cut tells a truncated subtree with unenforced constraints from one with none. An interface member counts as tag-bearing, since the walk enforces whatever it holds and its depth is client-controlled; the cut fails closed. */
func typeCanCarryValidationTag(targetType reflect.Type) bool {
    if cached, exists := nestedTagBearingTypeCache.Load(targetType); true == exists {
        return cached.(bool)
    }

    carries := typeCarriesValidationTag(targetType, make(map[reflect.Type]bool))

    nestedTagBearingTypeCache.Store(targetType, carries)

    return carries
}

func typeCarriesValidationTag(targetType reflect.Type, seen map[reflect.Type]bool) bool {
    if nil == targetType || true == seen[targetType] {
        return false
    }
    seen[targetType] = true

    switch targetType.Kind() {
    case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Map:
        /* a map key is never validated, so only the element type is followed */
        return typeCarriesValidationTag(targetType.Elem(), seen)
    case reflect.Interface:
        return true
    case reflect.Struct:
        for index := 0; index < targetType.NumField(); index++ {
            field := targetType.Field(index)

            if "" != field.Tag.Get("validate") {
                return true
            }

            if true == typeCarriesValidationTag(field.Type, seen) {
                return true
            }
        }

        return false
    default:
        return false
    }
}

/* visibleFieldCandidate pairs a field with the route it is reached through from the walked struct, so the dominance pick and the field it validates are decided from one record. */
type visibleFieldCandidate struct {
    field reflect.StructField
    route []int
}

/* structFieldStep is one step of a struct's validation plan: an exported embed whose own tag runs against the embed value, or a visible field under its json name; route is the field indexes from the walked struct, an embed between them dereferenced. */
type structFieldStep struct {
    field    reflect.StructField
    route    []int
    jsonName string
    embed    bool
}

/* structValidationPlanCache memoizes structValidationPlan: the fields a payload populates are a property of the type alone. */
var structValidationPlanCache sync.Map

/* structValidationPlan answers the steps Validate takes over a struct and VerifyType reads, so a value walk and a type walk select the same fields. */
func structValidationPlan(structType reflect.Type) []structFieldStep {
    if cached, exists := structValidationPlanCache.Load(structType); true == exists {
        return cached.([]structFieldStep)
    }

    stored, _ := structValidationPlanCache.LoadOrStore(structType, buildStructValidationPlan(structType))

    return stored.([]structFieldStep)
}

/* buildStructValidationPlan selects the fields of one json object, its own and those its embeds promote, resolved by encoding/json's dominance rules. Only the winners are validated, since only they are populated from a payload; the openapi mirror (collectStructFields) is kept in lockstep with this selection. */
func buildStructValidationPlan(structType reflect.Type) []structFieldStep {
    var plan []structFieldStep

    if true == promotesValidationTimeCodec(structType) {
        return plan
    }

    type embeddedLevelItem struct {
        itemType reflect.Type
        route    []int
        count    int
    }

    resolved := make(map[string]bool)

    embeddedSeen := make(map[reflect.Type]bool)
    embeddedSeen[structType] = true

    level := []*embeddedLevelItem{
        {itemType: structType, count: 1},
    }

    for 0 < len(level) {
        candidatesByName := make(map[string][]visibleFieldCandidate)
        var order []string

        nextByType := make(map[reflect.Type]*embeddedLevelItem)
        var nextLevel []*embeddedLevelItem

        for _, item := range level {
            for index := 0; index < item.itemType.NumField(); index++ {
                field := item.itemType.Field(index)

                route := append(append(make([]int, 0, len(item.route)+1), item.route...), index)

                if true == isPromotedValidationEmbed(field) {
                    /* the embed's own tag runs against the embed value, whose promoted fields a payload populates; an unexported embed's value cannot pass through Interface, so its tag stays out of reach */
                    if true == field.IsExported() {
                        plan = append(plan, structFieldStep{field: field, route: route, embed: true})
                    }

                    embeddedType := dereferencedValidationStructType(field.Type)
                    if true == embeddedSeen[embeddedType] {
                        continue
                    }

                    /* equal-depth paths duplicate a field, so a diamond annihilates in the dominance pick as in encoding/json */
                    nextItem, exists := nextByType[embeddedType]
                    if false == exists {
                        nextItem = &embeddedLevelItem{
                            itemType: embeddedType,
                            route:    route,
                        }
                        nextByType[embeddedType] = nextItem
                        nextLevel = append(nextLevel, nextItem)
                    }

                    nextItem.count = nextItem.count + 1
                    if 2 < nextItem.count {
                        nextItem.count = 2
                    }

                    continue
                }

                if false == field.IsExported() {
                    continue
                }

                jsonName, omit := validationJsonFieldName(field)
                if true == omit {
                    continue
                }

                if true == resolved[jsonName] {
                    continue
                }

                if _, seen := candidatesByName[jsonName]; false == seen {
                    order = append(order, jsonName)
                }

                duplicateCount := item.count
                if 2 < duplicateCount {
                    duplicateCount = 2
                }

                for copyIndex := 0; copyIndex < duplicateCount; copyIndex++ {
                    candidatesByName[jsonName] = append(candidatesByName[jsonName], visibleFieldCandidate{
                        field: field,
                        route: route,
                    })
                }
            }
        }

        for _, jsonName := range order {
            resolved[jsonName] = true

            winner, ok := dominantVisibleField(candidatesByName[jsonName])
            if false == ok {
                continue
            }

            plan = append(plan, structFieldStep{field: winner.field, route: winner.route, jsonName: jsonName})
        }

        for _, nextItem := range nextLevel {
            embeddedSeen[nextItem.itemType] = true
        }

        level = nextLevel
    }

    return plan
}

/* structFieldStepValue reaches the step's field from the walked struct; a nil embed pointer on the way yields the zero embed, so its promoted fields are validated against their zero values as a value embed's are. */
func structFieldStepValue(value reflect.Value, route []int) reflect.Value {
    for _, index := range route[:len(route)-1] {
        value = dereferencedValidationStructValue(value.Field(index))
    }

    return value.Field(route[len(route)-1])
}

/* validateStruct validates the fields of one json object along its validation plan. */
func (instance *Validator) validateStruct(value reflect.Value, path *validationPath, depth int, walk *validationWalk) ValidationErrors {
    var errors ValidationErrors

    owner := validationOwnerOf(value)

    for _, step := range structValidationPlan(value.Type()) {
        fieldValue := structFieldStepValue(value, step.route)

        if true == step.embed {
            errors = append(errors, instance.applyFieldRules(step.field, fieldValue, embeddedFieldPath(step.field, path), owner, walk)...)

            continue
        }

        if true == walk.exceeded {
            return errors
        }

        errors = append(errors, instance.validateVisibleField(step.field, fieldValue, step.jsonName, path, depth, owner, walk)...)
    }

    return errors
}

/* validateVisibleField applies the field's own tag and recurses into its value, under the json name of the field — the promoted fields of an embed keep the parent's path prefix, exactly as the payload spells them. */
func (instance *Validator) validateVisibleField(
    field reflect.StructField,
    value reflect.Value,
    jsonName string,
    path *validationPath,
    depth int,
    owner any,
    walk *validationWalk,
) ValidationErrors {
    var errors ValidationErrors

    if false == value.IsValid() {
        return errors
    }

    fieldPath := path.member(jsonName)

    errors = append(errors, instance.applyFieldRules(field, value, fieldPath, owner, walk)...)

    return append(errors, instance.validateReflected(value, fieldPath, depth+1, walk)...)
}

/* applyFieldRules spells the path only once the field carries a tag, since every rule and every error names the field. */
func (instance *Validator) applyFieldRules(field reflect.StructField, value reflect.Value, path *validationPath, owner any, walk *validationWalk) ValidationErrors {
    var errors ValidationErrors

    if false == value.IsValid() || true == walk.exceeded {
        return errors
    }

    validateTag := field.Tag.Get("validate")
    if true == validationTagDeclaresNothing(validateTag) {
        return errors
    }

    fieldPath := path.String()

    rules, err := parseValidationTag(validateTag)
    if nil != err {
        return walk.admit(ValidationErrors{NewValidationError(
            fieldPath,
            invalidValidationTagMessage,
            ErrorInvalidRuleSyntax,
            invalidValidationTagContext(validateTag, err),
        )})
    }

    for _, rule := range rules {
        if true == walk.exceeded {
            break
        }

        validationError := instance.validateRule(validationcontract.ValidationContext{Runtime: walk.runtime, Field: fieldPath, Owner: owner}, value.Interface(), rule)
        if false == exception.IsNil(validationError) {
            errors = append(errors, walk.admit(ValidationErrors{validationError})...)
        }
    }

    return errors
}

const invalidValidationTagMessage = "invalid validation tag syntax"

/* validationTagDeclaresNothing reads an absent tag and the skip marker; the trimmed comparison keeps a padded " - " a skip marker, in lockstep with the openapi mirror's splitRules. */
func validationTagDeclaresNothing(validateTag string) bool {
    trimmedTag := strings.TrimSpace(validateTag)

    return "" == trimmedTag || "-" == trimmedTag
}

func invalidValidationTagContext(validateTag string, err error) map[string]any {
    context := map[string]any{
        "tag": validateTag,
    }

    /* the parser names the comma-separated segment it refused; without it a long tag reports only that "the tag" is invalid */
    var parseError *exception.Error
    if true == goerrors.As(err, &parseError) {
        if part, exists := parseError.Context()["part"]; true == exists {
            context["part"] = part
        }
    }

    return context
}

/* ErrTypeDeclarationRefused is the cause VerifyType's refusal wraps: the type declares a validate tag no value can pass. */
var ErrTypeDeclarationRefused = goerrors.New("the type declares a validate tag no value can pass")

/* maxReportedDeclarationFaults bounds the faults one VerifyType refusal lists; the count names the rest. */
const maxReportedDeclarationFaults = 50

/* declarationFault is one validate tag VerifyType refuses, under the path a payload spells the field with; a sequence or a map member is spelled "[]". */
type declarationFault struct {
    field string
    tag   string
    rule  string
    code  string
    cause string
}

/* VerifyType reads the validate tags of the fields Validate walks for a value of the type, through pointers, sequences, map values and embeds, each type once, and refuses a tag no value can pass: an unreadable tag, an unknown rule, a parameter set its constraint refuses, a constraint reporting a declaration error. An interface member is not followed, since what it holds is chosen per value. Pure: no runtime, no I/O; a constraint registered after the call is not seen. */
func (instance *Validator) VerifyType(targetType reflect.Type) error {
    if nil == targetType {
        return nil
    }

    var faults []declarationFault
    instance.verifyTypeMembers(targetType, nil, make(map[reflect.Type]bool), &faults)

    if 0 == len(faults) {
        return nil
    }

    sort.SliceStable(faults, func(left int, right int) bool {
        return faults[left].field < faults[right].field
    })

    reported := faults
    if maxReportedDeclarationFaults < len(reported) {
        reported = reported[:maxReportedDeclarationFaults]
    }

    listed := make([]map[string]any, 0, len(reported))
    for _, fault := range reported {
        listed = append(listed, map[string]any{
            "field": fault.field,
            "tag":   fault.tag,
            "rule":  fault.rule,
            "code":  fault.code,
            "cause": fault.cause,
        })
    }

    context := exceptioncontract.Context{
        "type":   targetType.String(),
        "faults": listed,
    }

    if maxReportedDeclarationFaults < len(faults) {
        context["faultCount"] = len(faults)
    }

    return exception.NewError(ErrTypeDeclarationRefused.Error(), context, ErrTypeDeclarationRefused)
}

func (instance *Validator) verifyTypeMembers(targetType reflect.Type, path *validationPath, seen map[reflect.Type]bool, faults *[]declarationFault) {
    if true == seen[targetType] {
        return
    }
    seen[targetType] = true

    switch targetType.Kind() {
    case reflect.Ptr:
        instance.verifyTypeMembers(targetType.Elem(), path, seen, faults)
    case reflect.Slice, reflect.Array, reflect.Map:
        /* a map key is never validated, so only the element type is followed */
        instance.verifyTypeMembers(targetType.Elem(), path.bracketed(""), seen, faults)
    case reflect.Struct:
        for _, step := range structValidationPlan(targetType) {
            if true == step.embed {
                *faults = append(*faults, instance.declarationFaults(step.field, embeddedFieldPath(step.field, path))...)

                continue
            }

            fieldPath := path.member(step.jsonName)

            *faults = append(*faults, instance.declarationFaults(step.field, fieldPath)...)

            instance.verifyTypeMembers(step.field.Type, fieldPath, seen, faults)
        }
    }
}

/* declarationFaults reads one field's tag as applyFieldRules does, without a value. */
func (instance *Validator) declarationFaults(field reflect.StructField, path *validationPath) []declarationFault {
    validateTag := field.Tag.Get("validate")
    if true == validationTagDeclaresNothing(validateTag) {
        return nil
    }

    rules, err := parseValidationTag(validateTag)
    if nil != err {
        return []declarationFault{{
            field: path.String(),
            tag:   validateTag,
            code:  ErrorInvalidRuleSyntax,
            cause: err.Error(),
        }}
    }

    var faults []declarationFault
    for _, rule := range rules {
        constraint, refusal := instance.ruleConstraint(rule)
        if nil != refusal {
            cause := refusal.message
            if refusalCause, exists := refusal.context["cause"]; true == exists {
                cause = cause + ": " + fmt.Sprint(refusalCause)
            }

            faults = append(faults, declarationFault{field: path.String(), tag: validateTag, rule: rule.name, code: refusal.code, cause: cause})

            continue
        }

        reporter, reports := constraint.(validationcontract.DeclarationReporter)
        if false == reports {
            continue
        }

        declarationErr := reporter.DeclarationError()
        if true == exception.IsNil(declarationErr) {
            continue
        }

        /* a regex answers invalidPattern at request time, so its boot fault carries the same code */
        code := ErrorInvalidRuleSyntax
        if _, isRegex := constraint.(*Regex); true == isRegex {
            code = ConstraintRegexErrorInvalidPattern
        }

        faults = append(faults, declarationFault{field: path.String(), tag: validateTag, rule: rule.name, code: code, cause: declarationErr.Error()})
    }

    return faults
}

/* embeddedFieldPath names the embed the way an error can point at it: by its field name under the parent's path, since the embed itself has no json name of its own. */
func embeddedFieldPath(field reflect.StructField, path *validationPath) *validationPath {
    return path.member(field.Name)
}

/* dominantVisibleField mirrors encoding/json's dominance pick and the openapi mirror's dominantEmbeddedField: a single candidate wins, exactly one json-named candidate beats the untagged ones, and anything else is an ambiguity nothing populates, so nothing is validated. */
func dominantVisibleField(group []visibleFieldCandidate) (visibleFieldCandidate, bool) {
    if 1 == len(group) {
        return group[0], true
    }

    taggedIndex := -1
    taggedCount := 0
    for index, candidate := range group {
        if true == hasExplicitValidationJsonName(candidate.field) {
            taggedCount++
            taggedIndex = index
        }
    }

    if 1 == taggedCount {
        return group[taggedIndex], true
    }

    return visibleFieldCandidate{}, false
}

/* validationJsonFieldName mirrors the openapi mirror's jsonFieldName: it yields the name a payload spells the field with, and whether encoding/json omits it outright, whose zero value is then never validated. */
func validationJsonFieldName(field reflect.StructField) (string, bool) {
    tag := field.Tag.Get("json")
    if "-" == tag {
        return "", true
    }

    if "" == tag {
        return field.Name, false
    }

    parts := strings.Split(tag, ",")
    if "" == parts[0] {
        return field.Name, false
    }

    return parts[0], false
}

func hasExplicitValidationJsonName(field reflect.StructField) bool {
    tag := field.Tag.Get("json")
    if "" == tag {
        return false
    }

    parts := strings.Split(tag, ",")

    return "" != parts[0] && "-" != parts[0]
}

/* isPromotedValidationEmbed matches encoding/json's flattening and the openapi mirror's isPromotedEmbed: an anonymous struct, or pointer to one, without a json name flattens onto its parent, and a json-named embed is an ordinary field. An embedded time.Time flattens and contributes no name; promotesValidationTimeCodec settles the shape where it owns the whole body. */
func isPromotedValidationEmbed(field reflect.StructField) bool {
    if false == field.Anonymous {
        return false
    }

    tag := field.Tag.Get("json")
    if "-" == tag {
        return false
    }

    if "" != tag && "" != strings.Split(tag, ",")[0] {
        return false
    }

    embedded := field.Type
    for reflect.Ptr == embedded.Kind() {
        embedded = embedded.Elem()
    }

    return reflect.Struct == embedded.Kind()
}

var validationTimeType = reflect.TypeOf(time.Time{})
var validationJsonMarshalerInterfaceType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()

/* validationTimeCodecCache memoizes promotesValidationTimeCodec: the answer is a property of the type alone, and the decode probe below is then offered to a type once instead of once per value validated. */
var validationTimeCodecCache sync.Map

/* promotesValidationTimeCodec reports a struct a payload can only spell as an RFC 3339 string, which populates nothing else in it, so its constraints are not enforced. It asks both the encoding half, which promotesValidationTimeEncoding keeps identical to the openapi mirror, and the decode half. */
func promotesValidationTimeCodec(structType reflect.Type) bool {
    if cached, exists := validationTimeCodecCache.Load(structType); true == exists {
        return cached.(bool)
    }

    promotes := promotesValidationTimeEncoding(structType) && refusesValidationObjectBody(structType)

    /* LoadOrStore, so a concurrent first touch settles on one verdict: the probe runs application code whose answer is not guaranteed stable */
    stored, _ := validationTimeCodecCache.LoadOrStore(structType, promotes)

    return stored.(bool)
}

/* promotesValidationTimeEncoding reports a struct whose promoted json codec is time.Time's. It must stay identical to the openapi mirror's promotesEmbeddedTimeCodec, or a body the spec describes as a date-time string would be walked as an object. */
func promotesValidationTimeEncoding(structType reflect.Type) bool {
    if false == structType.Implements(validationJsonMarshalerInterfaceType) {
        return false
    }

    origin, depth, resolved := promotedValidationMarshalerOrigin(structType, make(map[reflect.Type]bool))
    if false == resolved {
        return false
    }

    return 0 < depth && validationTimeType == origin
}

/* refusesValidationObjectBody asks encoding/json whether a throwaway value of the type decodes an empty object, since reflect cannot tell a promoted UnmarshalJSON from a declared one. A refusal means no body populates a sibling; an acceptance or a panic keeps the constraints enforced. */
func refusesValidationObjectBody(structType reflect.Type) (refuses bool) {
    defer func() {
        if recovered := recover(); nil != recovered {
            refuses = false
        }
    }()

    return nil != json.Unmarshal([]byte("{}"), reflect.New(structType).Interface())
}

/* promotedValidationMarshalerOrigin must stay identical to the openapi mirror's promotedMarshalerOrigin: it reports which type declares the MarshalJSON in the value method set and at what depth, the shallowest winning and a tie promoting nothing. Unresolved (false) keeps the struct walked, the direction that keeps constraints enforced. */
func promotedValidationMarshalerOrigin(targetType reflect.Type, path map[reflect.Type]bool) (reflect.Type, int, bool) {
    if validationTimeType == targetType {
        return validationTimeType, 0, true
    }

    if reflect.Struct != targetType.Kind() {
        return targetType, 0, true
    }

    if true == path[targetType] {
        return nil, 0, false
    }
    path[targetType] = true
    defer delete(path, targetType)

    var winner reflect.Type
    winnerDepth := 0
    winnerCount := 0

    for index := 0; index < targetType.NumField(); index++ {
        field := targetType.Field(index)
        if false == field.Anonymous {
            continue
        }

        if false == field.Type.Implements(validationJsonMarshalerInterfaceType) {
            continue
        }

        embedded := field.Type
        if reflect.Ptr == embedded.Kind() {
            embedded = dereferencedValidationStructType(embedded)

            /* a pointer-receiver codec cannot be followed through the embed, so the origin is unresolved */
            if false == embedded.Implements(validationJsonMarshalerInterfaceType) {
                return nil, 0, false
            }
        }

        origin, originDepth, resolved := promotedValidationMarshalerOrigin(embedded, path)
        if false == resolved {
            return nil, 0, false
        }

        originDepth++

        if 0 == winnerCount || originDepth < winnerDepth {
            winner = origin
            winnerDepth = originDepth
            winnerCount = 1

            continue
        }

        if originDepth == winnerDepth {
            winnerCount++
        }
    }

    if 1 != winnerCount {
        return targetType, 0, true
    }

    return winner, winnerDepth, true
}

func dereferencedValidationStructType(targetType reflect.Type) reflect.Type {
    for reflect.Ptr == targetType.Kind() {
        targetType = targetType.Elem()
    }

    return targetType
}

/* dereferencedValidationStructValue unwraps an embed value; a nil pointer yields the zero embed, so its promoted fields are validated against their zero values as a value embed's are. */
func dereferencedValidationStructValue(value reflect.Value) reflect.Value {
    for true == value.IsValid() && reflect.Ptr == value.Kind() {
        if true == value.IsNil() {
            return reflect.New(dereferencedValidationStructType(value.Type())).Elem()
        }

        value = value.Elem()
    }

    return value
}

func (instance *Validator) validateSequence(value reflect.Value, path *validationPath, depth int, walk *validationWalk) ValidationErrors {
    var errors ValidationErrors

    if reflect.Slice == value.Kind() {
        if reflect.Uint8 == value.Type().Elem().Kind() {
            /* a byte slice is a scalar payload, never a sequence of validatable elements */
            return errors
        }

        if true == value.IsNil() {
            return errors
        }
    }

    if false == sequenceElementCanCarryValidation(value.Type().Elem()) {
        return errors
    }

    truncated := false
    for index := 0; index < value.Len() && false == walk.exceeded; index++ {
        if true == memberReachesTheCut(value.Index(index), depth+1, walk) {
            if false == truncated {
                truncated = true
                errors = append(errors, walk.admit(ValidationErrors{nestingDepthExceededError(path, walk.limits.maxNestingDepth)})...)
            }

            continue
        }

        elementPath := path.element(index)

        errors = append(errors, instance.validateReflected(value.Index(index), elementPath, depth+1, walk)...)
    }

    return errors
}

/* sequenceElementCanCarryValidation answers false for a scalar element kind, which validateReflected answers nothing for, so a []int or a []string is not walked element by element */
func sequenceElementCanCarryValidation(elementType reflect.Type) bool {
    switch elementType.Kind() {
    case reflect.Interface, reflect.Ptr, reflect.Struct, reflect.Slice, reflect.Array, reflect.Map:
        return true
    default:
        return false
    }
}

func (instance *Validator) validateMap(value reflect.Value, path *validationPath, depth int, walk *validationWalk) ValidationErrors {
    var errors ValidationErrors

    if true == value.IsNil() {
        return errors
    }

    truncated := false
    /* the entries are walked in key order, so the MaxErrors cut keeps the same entries for the same body */
    keys := value.MapKeys()
    sort.SliceStable(keys, func(left int, right int) bool {
        return mapKeyLess(keys[left], keys[right])
    })

    for _, key := range keys {
        if true == walk.exceeded {
            break
        }

        entryValue := value.MapIndex(key)

        if true == memberReachesTheCut(entryValue, depth+1, walk) {
            if false == truncated {
                truncated = true
                errors = append(errors, walk.admit(ValidationErrors{nestingDepthExceededError(path, walk.limits.maxNestingDepth)})...)
            }

            continue
        }

        elementPath := path.entry(key, walk.limits.maxRenderedMapKeyLength)

        errors = append(errors, instance.validateReflected(entryValue, elementPath, depth+1, walk)...)
    }

    return errors
}

/* mapKeyLess orders two map keys: an interface key by what it holds, kinds apart by kind, a string, a number and a bool by value, any other key by its fmt rendering when it can be read, else as equal, the stable sort keeping them as found */
func mapKeyLess(left reflect.Value, right reflect.Value) bool {
    for reflect.Interface == left.Kind() && false == left.IsNil() {
        left = left.Elem()
    }

    for reflect.Interface == right.Kind() && false == right.IsNil() {
        right = right.Elem()
    }

    if left.Kind() != right.Kind() {
        return left.Kind() < right.Kind()
    }

    switch left.Kind() {
    case reflect.String:
        return left.String() < right.String()
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
        return left.Int() < right.Int()
    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
        return left.Uint() < right.Uint()
    case reflect.Float32, reflect.Float64:
        return left.Float() < right.Float()
    case reflect.Bool:
        return false == left.Bool() && true == right.Bool()
    }

    if false == left.CanInterface() || false == right.CanInterface() {
        return false
    }

    return fmt.Sprint(left.Interface()) < fmt.Sprint(right.Interface())
}

/* ruleRefusal is why a rule resolves to no constraint, spelled as the field error Validate answers for it. */
type ruleRefusal struct {
    message string
    code    string
    context map[string]any
}

/* ruleConstraint answers the constraint a rule resolves to, or the refusal of its declaration: an unknown name or a parameter set the constraint refuses. Validate and VerifyType both ask it, so a value and a type are refused alike. */
func (instance *Validator) ruleConstraint(rule validationRule) (validationcontract.Constraint, *ruleRefusal) {
    instance.initializeConstraints()

    instance.mutex.RLock()
    _, exists := instance.constraints[rule.name]
    instance.mutex.RUnlock()

    if false == exists {
        return nil, &ruleRefusal{
            message: "unknown validation rule",
            code:    ErrorUnknownRule,
            context: map[string]any{
                "rule": rule.name,
            },
        }
    }

    constraint, parametersOk, refusalCause := instance.createConstraintWithParameters(rule.name, rule.parameters)
    if false == parametersOk {
        context := map[string]any{
            "rule":       rule.name,
            "parameters": copyValidationRuleParameters(rule.parameters),
        }

        if "" != refusalCause {
            context["cause"] = refusalCause
        }

        return nil, &ruleRefusal{
            message: "invalid validation rule parameter",
            code:    ErrorInvalidRuleSyntax,
            context: context,
        }
    }

    return constraint, nil
}

func (instance *Validator) validateRule(validationContext validationcontract.ValidationContext, value any, rule validationRule) validationcontract.ValidationError {
    fieldName := validationContext.Field

    constraint, refusal := instance.ruleConstraint(rule)
    if nil != refusal {
        return NewValidationError(fieldName, refusal.message, refusal.code, refusal.context)
    }

    err := constraint.Validate(validationContext, value)
    /* IsNil, since a custom constraint returning a concrete error variable answers a typed nil on success */
    if true == exception.IsNil(err) {
        return nil
    }

    if "" != err.Field() {
        return err
    }

    return NewValidationError(
        fieldName,
        err.Message(),
        err.Code(),
        err.Context(),
    )
}

/* constraintCacheKey encodes a rule name and its parameters into one lookup key. Every component is length-prefixed and the parameter keys are sorted, so the encoding is injective: no two distinct (name, parameters) pairs can produce the same key whatever characters the tag spells them with. */
func constraintCacheKey(name string, parameters map[string]string) string {
    keys := make([]string, 0, len(parameters))
    for key := range parameters {
        keys = append(keys, key)
    }
    sort.Strings(keys)

    builder := strings.Builder{}
    builder.WriteString(strconv.Itoa(len(name)))
    builder.WriteString(":")
    builder.WriteString(name)

    for _, key := range keys {
        value := parameters[key]

        builder.WriteString(strconv.Itoa(len(key)))
        builder.WriteString(":")
        builder.WriteString(key)
        builder.WriteString(strconv.Itoa(len(value)))
        builder.WriteString(":")
        builder.WriteString(value)
    }

    return builder.String()
}

func (instance *Validator) createConstraintWithParameters(name string, parameters map[string]string) (validationcontract.Constraint, bool, string) {
    instance.initializeConstraints()

    instance.mutex.RLock()
    constraint := instance.constraints[name]
    instance.mutex.RUnlock()

    /* latent: the registry is append-only, so this guard only keeps a future removal from reaching a Validate call on a nil interface */
    if true == exception.IsNil(constraint) {
        return nil, false, "constraint is not registered"
    }

    if 0 == len(parameters) {
        /* a parameterized rule named without parameters fails closed: the registered instance is a template for WithParameters, not a fallback */
        if _, parameterized := constraint.(validationcontract.ParameterizedConstraint); true == parameterized {
            return nil, false, "constraint requires parameters"
        }

        return constraint, true, ""
    }

    cacheKey := constraintCacheKey(name, parameters)

    if cached, exists := instance.constructedConstraints.Load(cacheKey); true == exists {
        constructed := cached.(constructedConstraint)

        return constructed.constraint, constructed.ok, constructed.refusalCause
    }

    configured, configuredOk, refusalCause := buildConstraintWithParameters(constraint, parameters)

    /* LoadOrStore, so a concurrent first touch settles on one shared constraint; refusals are cached too, WithParameters being a pure function of its parameters */
    stored, _ := instance.constructedConstraints.LoadOrStore(cacheKey, constructedConstraint{constraint: configured, ok: configuredOk, refusalCause: refusalCause})
    constructed := stored.(constructedConstraint)

    return constructed.constraint, constructed.ok, constructed.refusalCause
}

func buildConstraintWithParameters(constraint validationcontract.Constraint, parameters map[string]string) (validationcontract.Constraint, bool, string) {
    parameterized, ok := constraint.(validationcontract.ParameterizedConstraint)
    if false == ok {
        /* parameters the registered constraint cannot consume fail closed */
        return nil, false, "constraint does not accept parameters"
    }

    /* the parameter map belongs to the memoized parse, so the constraint is handed a copy */
    configured, withParametersErr := parameterized.WithParameters(copyValidationRuleParameters(parameters))
    if nil != withParametersErr {
        /* the refusal reason travels with the verdict, so a malformed tag, a rejected parameter value and a constraint that takes no parameters are told apart */
        return nil, false, withParametersErr.Error()
    }

    if true == exception.IsNil(configured) {
        return nil, false, "constraint construction returned nil"
    }

    return configured, true, ""
}
