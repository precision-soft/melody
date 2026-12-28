package config

import (
    "errors"
    "fmt"
    "sort"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
)

/* errUndefinedParameterReference is the cause of the undefined-parameter error, so the constructor's tolerant pass recognizes exactly this failure: the composition root registers its parameters between construction and boot. */
var errUndefinedParameterReference = errors.New("undefined parameter key")

/* errUndefinedEnvironmentKey is the cause of the undefined-key error, so a declaration reading a key another module declares later waits for the boot pass */
var errUndefinedEnvironmentKey = errors.New("undefined environment key")

/* Resolve resolves every parameter's template in one order-independent batch and settles the ones the constructor's tolerant pass deferred; a reference that is still undefined here is the error that pass postponed. */
func (instance *Configuration) Resolve() error {
    return instance.resolveAll(false)
}

func (instance *Configuration) resolveAll(deferUnresolvedReferences bool) error {
    /* the resolution mutates the shared parameter map under the write lock and reaches parameters only through the lock-free getInternalParameter, so the lock is not re-entered; each value is written through storeValue, since a consumer reads it through the parameter's own lock */
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    /* once the application serves, a re-resolution reconfigures nothing and only rewrites the store under settled readers, so it is refused; the flag is read under the same write lock, so a racing MarkServing cannot slip between the check and the rewrite */
    if true == instance.serving.Load() {
        return exception.NewError(
            "cannot resolve the configuration once the application has begun serving; parameters must be registered and resolved during boot",
            nil,
            nil,
        )
    }

    /* a key is no parameter, so the credential an undeclared MELODY_ key may hold is marked on the key, before its readers resolve */
    if false == deferUnresolvedReferences {
        for _, key := range instance.undeclaredEnvironmentKeysLocked() {
            instance.recordExplicitSecretEnvironmentKeyLocked(key)
            instance.propagateEnvironmentKeySecretMarkLocked(key)
        }
    }

    /* walked sorted so the failure names the same parameter on every boot */
    names := make([]string, 0, len(instance.parameters))
    for name := range instance.parameters {
        names = append(names, name)
    }
    sort.Strings(names)

    for _, name := range names {
        parameter := instance.parameters[name]

        if KernelProjectDirectory == name {
            continue
        }

        template := parameter.template

        stringValue, ok := template.(string)
        if false == ok {
            parameter.storeValue(template)

            continue
        }

        if "" == stringValue {
            parameter.storeValue(stringValue)

            continue
        }

        value, resolveTemplateErr := instance.resolveTemplate(
            stringValue,
            name,
            make(map[string]bool),
            make(map[string]bool),
        )
        if nil != resolveTemplateErr {
            /* only the undefined-reference failure is deferrable, and only outside the reserved namespace: a kernel.* parameter is registered by melody before this pass and read by the views the constructor builds right after it, so no later registration repairs it */
            if true == deferUnresolvedReferences &&
                false == instance.isReserved(name) &&
                true == errors.Is(resolveTemplateErr, errUndefinedParameterReference) {
                parameter.deferred.Store(true)

                continue
            }

            failureContext := map[string]any{
                "parameterName": name,
            }

            /* the environment key is named beside the parameter, since the operator wrote only the key; a runtime parameter has none */
            if "" != parameter.environmentKey && parameter.environmentKey != name {
                failureContext["environmentKey"] = parameter.environmentKey
            }

            if true == parameter.overridden {
                failureContext["overridden"] = true
            }

            return exception.NewError(
                "failed to resolve parameter",
                failureContext,
                resolveTemplateErr,
            )
        }

        parameter.storeValue(value)
        parameter.deferred.Store(false)
    }

    instance.resolved = true

    return nil
}

/* resolveTemplate resolves one parameter's template. The guard on the parameter name turns a self-reference — direct, or through any chain of parameters and environment keys — into an error instead of an endless recursion. */
func (instance *Configuration) resolveTemplate(
    value string,
    currentKey string,
    resolvingParameters map[string]bool,
    resolvingEnvironmentKeys map[string]bool,
) (string, error) {
    if true == resolvingParameters[currentKey] {
        return "", exception.NewError(
            "circular parameter reference detected",
            map[string]any{
                "parameterName": currentKey,
            },
            nil,
        )
    }

    resolvingParameters[currentKey] = true
    defer func() {
        delete(resolvingParameters, currentKey)
    }()

    return instance.scanTemplate(value, currentKey, resolvingParameters, resolvingEnvironmentKeys)
}

/* scanTemplate walks the template left to right, deciding at each percent what it opens: the %% escape, an %env(...)% placeholder, a %parameter% reference, or nothing, a lone percent being data. A referenced value is spliced in as data, never rescanned, so a password holding a percent survives and adjacent placeholders (%a%%b%) resolve. Whatever the scan cannot resolve is an error, so no placeholder survives into a resolved value. */
func (instance *Configuration) scanTemplate(
    value string,
    currentKey string,
    resolvingParameters map[string]bool,
    resolvingEnvironmentKeys map[string]bool,
) (string, error) {
    var builder strings.Builder

    index := 0
    for index < len(value) {
        percentOffset := strings.IndexByte(value[index:], '%')
        if 0 > percentOffset {
            builder.WriteString(value[index:])

            break
        }

        builder.WriteString(value[index : index+percentOffset])
        index = index + percentOffset

        if index+1 < len(value) && '%' == value[index+1] {
            builder.WriteByte('%')
            index = index + 2

            continue
        }

        if true == strings.HasPrefix(value[index:], "%env(") {
            resolvedEnvironment, consumedLength, environmentErr := instance.resolveEnvironmentPlaceholder(
                value[index:],
                index,
                currentKey,
                resolvingParameters,
                resolvingEnvironmentKeys,
            )
            if nil != environmentErr {
                return "", environmentErr
            }

            if 0 < consumedLength {
                builder.WriteString(resolvedEnvironment)
                index = index + consumedLength

                continue
            }

            /* another percent interrupted before a closer: the fragment is not a placeholder and the percent is data */
            builder.WriteByte('%')
            index = index + 1

            continue
        }

        parameterKey, consumedLength, referenceOpened := parseParameterPlaceholder(value[index:])
        if 0 == consumedLength {
            /* a name-shaped run a percent opened and nothing closed is a reference with a typo, not data, since a literal percent must be doubled. The run is not reported, being a slice of the value by construction; the offset of the percent locates it. */
            if true == referenceOpened {
                return "", exception.NewError(
                    "malformed parameter reference in template; a reference closes with a percent (%name%) and a literal percent is written doubled (a password written as pa%%ss%%word resolves to pa%ss%word)",
                    map[string]any{
                        "parameterName": currentKey,
                        "offset":        index,
                    },
                    nil,
                )
            }

            builder.WriteByte('%')
            index = index + 1

            continue
        }

        resolvedParameter, parameterErr := instance.resolveParameterReference(
            parameterKey,
            currentKey,
            resolvingParameters,
            resolvingEnvironmentKeys,
        )
        if nil != parameterErr {
            instance.locateUndefinedReference(parameterErr, currentKey, index)

            return "", parameterErr
        }

        builder.WriteString(resolvedParameter)
        index = index + consumedLength
    }

    return builder.String(), nil
}

/* nameEnvironmentValueRefusal adds the environment key to a refusal raised while its value was being scanned under the reading parameter's name, so the offset is read against the right string. The innermost read adds it once, and a %parameter% reference inside the value, scanned under its own name, is left alone. */
func nameEnvironmentValueRefusal(refusalErr error, environmentKey string, readingParameter string) {
    var refusal *exception.Error
    if false == errors.As(refusalErr, &refusal) || nil == refusal {
        return
    }

    refusalContext := refusal.Context()
    if _, carriesOffset := refusalContext["offset"]; false == carriesOffset {
        return
    }

    if readingParameter != refusalContext["parameterName"] {
        return
    }

    if _, alreadyNamed := refusalContext["environmentKey"]; true == alreadyNamed {
        return
    }

    refusal.SetContextValue("environmentKey", environmentKey)

    /* the refusal was raised inside an environment value, which commonly holds a credential */
    withholdReferenceName(refusal)
}

/* locateUndefinedReference adds the offset of an undefined reference to the refusal raised for the value being scanned, and withholds the name it spelled when the reading parameter holds a credential, since the run between two percents of such a value is a slice of it */
func (instance *Configuration) locateUndefinedReference(refusalErr error, currentKey string, offset int) {
    var refusal *exception.Error
    if false == errors.As(refusalErr, &refusal) || nil == refusal || false == errors.Is(refusalErr, errUndefinedParameterReference) {
        return
    }

    refusalContext := refusal.Context()
    if currentKey != refusalContext["parameterName"] {
        return
    }

    if _, located := refusalContext["offset"]; true == located {
        return
    }

    refusal.SetContextValue("offset", offset)

    currentParameter := instance.getInternalParameter(currentKey)
    if nil != currentParameter && true == currentParameter.isSecret.Load() {
        withholdReferenceName(refusal)
    }
}

/* withholdReferenceName replaces the name an undefined reference spelled by its length */
func withholdReferenceName(refusal *exception.Error) {
    if false == errors.Is(refusal, errUndefinedParameterReference) {
        return
    }

    refusalContext := refusal.Context()
    parameterKey, named := refusalContext["parameterKey"].(string)
    if false == named {
        return
    }

    delete(refusalContext, "parameterKey")
    refusalContext["parameterKeyLength"] = len(parameterKey)
    refusal.SetContext(refusalContext)
}

/* resolveEnvironmentPlaceholder resolves one %env(...)% construct at the start of the fragment. A candidate interrupted by another percent before any ")%" consumes nothing and the percent is data; a fragment with no closer, and a closed fragment that is not well-formed, are errors, carrying the offset of the opening percent in place of the text. */
func (instance *Configuration) resolveEnvironmentPlaceholder(
    fragment string,
    percentOffset int,
    currentKey string,
    resolvingParameters map[string]bool,
    resolvingEnvironmentKeys map[string]bool,
) (string, int, error) {
    /* the candidate ends at the first ")%" no percent interrupts, so a literal "%env(" is not read up to another placeholder's closer; a ")" that closes nothing does not end the search */
    innerEnd := len("%env(")
    for innerEnd < len(fragment) && '%' != fragment[innerEnd] {
        if ')' == fragment[innerEnd] && innerEnd+1 < len(fragment) && '%' == fragment[innerEnd+1] {
            break
        }

        innerEnd = innerEnd + 1
    }

    if innerEnd >= len(fragment) {
        /* nothing of the fragment reaches the error context: with no closer it runs to the end of the value, so it is a slice of the value, possibly a credential; the offset locates it */
        return "", 0, exception.NewError(
            "unterminated environment placeholder in template; %env( opens a placeholder that must close with )%, and a literal percent is written doubled (%%)",
            map[string]any{
                "parameterName": currentKey,
                "offset":        percentOffset,
            },
            nil,
        )
    }

    if '%' == fragment[innerEnd] {
        return "", 0, nil
    }

    candidate := fragment[:innerEnd+2]

    submatches := envPlaceholderPattern.FindStringSubmatch(candidate)
    if nil == submatches || candidate != submatches[0] {
        /* only a candidate spelled in key-grammar characters reaches the error context: the span may hold pasted text, a credential among it */
        reportedPlaceholder := "%env(<redacted>)%"
        if true == isKeyGrammarText(candidate[len("%env("):len(candidate)-len(")%")]) {
            reportedPlaceholder = candidate
        }

        return "", 0, exception.NewError(
            "malformed environment placeholder in template; the only form is %env(KEY)%; a key's fallback is the Default of its EnvironmentKey declaration, and a type cast belongs on the typed accessor (Bool, Int, Float, Duration) rather than in the placeholder",
            map[string]any{
                "parameterName": currentKey,
                "placeholder":   reportedPlaceholder,
            },
            nil,
        )
    }

    environmentKey := submatches[1]

    /* the guard turns a self-referential environment text into an error */
    if true == resolvingEnvironmentKeys[environmentKey] {
        return "", 0, exception.NewError(
            "circular reference detected while resolving placeholders",
            map[string]any{
                "parameterName":  currentKey,
                "environmentKey": environmentKey,
            },
            nil,
        )
    }

    environmentText, isKnown := instance.environmentKeyText(environmentKey, true)
    if true == isKnown {
        resolvingEnvironmentKeys[environmentKey] = true

        resolvedEnvironmentText, environmentTextErr := instance.scanTemplate(
            environmentText,
            currentKey,
            resolvingParameters,
            resolvingEnvironmentKeys,
        )

        delete(resolvingEnvironmentKeys, environmentKey)

        if nil != environmentTextErr {
            nameEnvironmentValueRefusal(environmentTextErr, environmentKey, currentKey)

            return "", 0, environmentTextErr
        }

        /* a dsn assembled from a secret key is redacted too */
        if true == instance.secretEnvironmentKeys[environmentKey] {
            currentParameter := instance.getInternalParameter(currentKey)
            if nil != currentParameter {
                currentParameter.isSecret.Store(true)
            }
        }

        return resolvedEnvironmentText, len(candidate), nil
    }

    /* the raw value is not embedded: it commonly holds inline credentials, and the error context reaches the logs; the environment key identifies the placeholder */
    return "", 0, exception.NewError(
        "undefined environment key in template",
        map[string]any{
            "parameterName":  currentKey,
            "environmentKey": environmentKey,
        },
        errUndefinedEnvironmentKey,
    )
}

func (instance *Configuration) isEnvironmentKey(name string) bool {
    if _, isDeclared := instance.declaredEnvironmentKeys[name]; true == isDeclared {
        return true
    }

    if nil == instance.environment {
        return false
    }

    _, isLoaded := instance.environment.Get(name)

    return isLoaded
}

/* a blank line under a declared rule is unset, as the framework reads its own limits */
func (instance *Configuration) environmentKeyText(environmentKey string, includeDeclaredDefault bool) (string, bool) {
    declared, isDeclared := instance.declaredEnvironmentKeys[environmentKey]

    if nil != instance.environment {
        line, isSet := instance.environment.Get(environmentKey)
        if true == isSet {
            blankUnderARule := true == isDeclared && false == exception.IsNil(declared.declaration.Rule) && "" == strings.TrimSpace(line)
            if false == blankUnderARule {
                return line, true
            }
        }
    }

    if true == isDeclared && true == includeDeclaredDefault {
        return declared.declaration.Default, true
    }

    return "", false
}

/* resolveParameterReference resolves one referenced parameter and splices its resolved value in as data. The referenced value is stored only during boot, since a post-boot re-resolution changes nothing. A secret marking travels to the reader, so an assembled dsn is redacted beside its credential. */
func (instance *Configuration) resolveParameterReference(
    parameterKey string,
    currentKey string,
    resolvingParameters map[string]bool,
    resolvingEnvironmentKeys map[string]bool,
) (string, error) {
    referencedParameter := instance.getInternalParameter(parameterKey)
    if nil == referencedParameter && true == instance.isEnvironmentKey(parameterKey) {
        /* the sentinel cause lets the tolerant pass defer it like any undefined reference */
        return "", exception.NewError(
            "a template references an environment key as a parameter; a key is read as %env(KEY)%",
            map[string]any{
                "parameterName": currentKey,
                "parameterKey":  parameterKey,
            },
            errUndefinedParameterReference,
        )
    }

    if successor, isRenamed := renamedKernelParameterMap[parameterKey]; nil == referencedParameter && true == isRenamed {
        return "", exception.NewError(
            "a template reads %"+parameterKey+"%, which is now %"+successor+"%",
            map[string]any{
                "parameterKey":  parameterKey,
                "parameterName": currentKey,
            },
            errUndefinedParameterReference,
        )
    }

    if nil == referencedParameter {
        /* the raw value is not embedded: it commonly holds inline credentials, and the error context reaches the logs. The sentinel cause lets the tolerant pass defer exactly this failure. */
        return "", exception.NewError(
            "undefined parameter key in template; a value that contains a literal percent rather than a reference must double it (a password written as pa%%ss%%word resolves to pa%ss%word)",
            map[string]any{
                "parameterKey":  parameterKey,
                "parameterName": currentKey,
            },
            errUndefinedParameterReference,
        )
    }

    templateString, ok := referencedParameter.template.(string)
    if false == ok {
        /* the raw value is not embedded: a non-string parameter may be a signing key, so only its type identifies it */
        return "", exception.NewError(
            "parameter environment value must be string for template resolution",
            map[string]any{
                "parameterKey":         parameterKey,
                "environmentValueType": fmt.Sprintf("%T", referencedParameter.template),
            },
            nil,
        )
    }

    /* the project directory is a filesystem path, not a template: a literal percent in it survives a reference */
    if KernelProjectDirectory == parameterKey {
        return templateString, nil
    }

    resolvedReferencedValue, resolveErr := instance.resolveTemplate(
        templateString,
        parameterKey,
        resolvingParameters,
        resolvingEnvironmentKeys,
    )
    if nil != resolveErr {
        return "", resolveErr
    }

    if readThrough, holdsTheKey := internal.KeyAsWrittenKernelParameters[parameterKey]; true == holdsTheKey && "" == resolvedReferencedValue {
        return "", exception.NewError(
            "a template references a kernel parameter that holds its key as written, empty where the key is unset, never the value the application resolved",
            map[string]any{
                "parameterName": currentKey,
                "parameterKey":  parameterKey,
                "readThrough":   readThrough,
            },
            nil,
        )
    }

    if false == instance.resolved {
        referencedParameter.storeValue(resolvedReferencedValue)
        referencedParameter.deferred.Store(false)
    }

    if true == referencedParameter.isSecret.Load() {
        currentParameter := instance.getInternalParameter(currentKey)
        if nil != currentParameter {
            currentParameter.isSecret.Store(true)
        }
    }

    return resolvedReferencedValue, nil
}

/* templateCarriesConstruct answers whether a scan of the value would do anything at all, so a pre-boot registration is deferred exactly when its raw value is not its resolved value. It dispatches on each percent as scanTemplate does and resolves nothing. */
func templateCarriesConstruct(value string) bool {
    index := 0
    for index < len(value) {
        percentOffset := strings.IndexByte(value[index:], '%')
        if 0 > percentOffset {
            return false
        }

        index = index + percentOffset

        if index+1 < len(value) && '%' == value[index+1] {
            return true
        }

        if true == strings.HasPrefix(value[index:], "%env(") {
            return true
        }

        _, consumedLength, referenceOpened := parseParameterPlaceholder(value[index:])
        if 0 < consumedLength || true == referenceOpened {
            return true
        }

        index = index + 1
    }

    return false
}

/* parseParameterPlaceholder reads a %name% reference at the start of the fragment and reports the name and the consumed length; a name may be one character. Zero consumed with the opened flag means a name-shaped run nothing closed; without it the percent is data. */
func parseParameterPlaceholder(fragment string) (string, int, bool) {
    if 2 > len(fragment) {
        return "", 0, false
    }

    if false == isParameterNameStartCharacter(fragment[1]) {
        return "", 0, false
    }

    end := 2
    for end < len(fragment) && true == isParameterNameCharacter(fragment[end]) {
        end = end + 1
    }

    if end >= len(fragment) || '%' != fragment[end] {
        return fragment[1:end], 0, true
    }

    return fragment[1:end], end + 1, false
}

func isParameterNameStartCharacter(character byte) bool {
    return ('A' <= character && 'Z' >= character) || ('a' <= character && 'z' >= character) || '_' == character
}

func isParameterNameCharacter(character byte) bool {
    return true == isParameterNameStartCharacter(character) || ('0' <= character && '9' >= character) || '.' == character
}

func isKeyGrammarText(text string) bool {
    for index := 0; index < len(text); index = index + 1 {
        if false == isParameterNameCharacter(text[index]) && ':' != text[index] {
            return false
        }
    }

    return true
}
