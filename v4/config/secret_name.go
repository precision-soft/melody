package config

import (
    "slices"
    "sort"
    "strings"
    "unicode"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

const secretNameWildcard = "*"

/* DefaultSecretNamePatterns answers the patterns a nil ApplicationConfig.SecretNamePatterns stands for, a fresh list on every call. */
func DefaultSecretNamePatterns() []string {
    return []string{
        "*SECRET*",
        "*SECRETS*",
        "*PASSWORD*",
        "*PASSWORDS*",
        "*PASSWD*",
        "*PASS*",
        "*PWD*",
        "*PASSPHRASE*",
        "*TOKEN*",
        "*TOKENS*",
        "*CREDENTIAL*",
        "*CREDENTIALS*",
        "*_KEY",
        "*_KEY_*",
        "*APIKEY*",
        "*PRIVATE_KEY*",
        "*PRIVATEKEY*",
        "*_DSN",
        "*DATABASE_URL*",
    }
}

/* a pattern is a sequence of words, a * standing for any number of whole words; a name is read as its runs of letters, a lowercase letter followed by an uppercase one starting a new word */
type secretNamePattern struct {
    readings [][]string
}

func (instance secretNamePattern) matches(name string) bool {
    for _, words := range secretNameReadings(name) {
        for _, tokens := range instance.readings {
            if true == matchSecretNameTokens(tokens, words) {
                return true
            }
        }
    }

    return false
}

func matchSecretNameTokens(tokens []string, words []string) bool {
    if 0 == len(tokens) {
        return 0 == len(words)
    }

    if secretNameWildcard == tokens[0] {
        for skipped := 0; skipped <= len(words); skipped++ {
            if true == matchSecretNameTokens(tokens[1:], words[skipped:]) {
                return true
            }
        }

        return false
    }

    if 0 == len(words) || tokens[0] != words[0] {
        return false
    }

    return matchSecretNameTokens(tokens[1:], words[1:])
}

/* a name is read with an uppercase run kept whole and again split before the run's last capital when a lowercase letter follows, so APIKey reads APIKEY and API KEY */
func secretNameReadings(name string) [][]string {
    joined := secretNameWords(name, false)
    split := secretNameWords(name, true)
    if true == slices.Equal(joined, split) {
        return [][]string{joined}
    }

    return [][]string{joined, split}
}

func secretNameWords(name string, acronymBoundary bool) []string {
    words := make([]string, 0)
    word := strings.Builder{}
    characters := []rune(name)

    for index, character := range characters {
        if false == unicode.IsLetter(character) {
            /* a lone letter glued to a digit is a version or a model, V2 or X509, and is dropped with the digit */
            if true == acronymBoundary && true == unicode.IsDigit(character) && 1 == utf8.RuneCountInString(word.String()) {
                word.Reset()
            }

            words = closeSecretNameWord(words, &word)

            continue
        }

        if true == isCamelCaseBoundary(characters, index, acronymBoundary) {
            words = closeSecretNameWord(words, &word)
        }

        word.WriteRune(character)
    }

    return closeSecretNameWord(words, &word)
}

func closeSecretNameWord(words []string, word *strings.Builder) []string {
    if 0 == word.Len() {
        return words
    }

    words = append(words, strings.ToUpper(word.String()))
    word.Reset()

    return words
}

func isCamelCaseBoundary(characters []rune, index int, acronymBoundary bool) bool {
    if 0 == index {
        return false
    }

    previous := characters[index-1]
    character := characters[index]
    if true == unicode.IsLower(previous) && true == unicode.IsUpper(character) {
        return true
    }

    return true == acronymBoundary &&
        true == unicode.IsUpper(previous) &&
        true == unicode.IsUpper(character) &&
        index+1 < len(characters) &&
        true == unicode.IsLower(characters[index+1])
}

func isSecretNameSeparator(character rune) bool {
    return '_' == character || '.' == character || '-' == character
}

func compileSecretNamePatterns(patterns []string, field string) ([]secretNamePattern, error) {
    if nil == patterns {
        patterns = DefaultSecretNamePatterns()
    }

    compiled := make([]secretNamePattern, 0, len(patterns))
    for index, pattern := range patterns {
        tokens, reason := secretNamePatternTokens(pattern, false)
        if "" != reason {
            return nil, exception.NewError(
                "a secret name pattern is malformed",
                exceptioncontract.Context{
                    "field":   field,
                    "index":   index,
                    "pattern": pattern,
                    "reason":  reason,
                },
                nil,
            )
        }

        readings := [][]string{tokens}
        splitTokens, _ := secretNamePatternTokens(pattern, true)
        if false == slices.Equal(tokens, splitTokens) {
            readings = append(readings, splitTokens)
        }

        compiled = append(compiled, secretNamePattern{readings: readings})
    }

    return compiled, nil
}

func secretNamePatternTokens(pattern string, acronymBoundary bool) ([]string, string) {
    if "" == strings.TrimSpace(pattern) {
        return nil, "the pattern is empty"
    }

    tokens := make([]string, 0)
    word := strings.Builder{}
    /* a separator must stand between two words or a word and a wildcard */
    separatorPending := false
    literalWords := 0
    characters := []rune(pattern)

    closeWord := func() {
        if 0 < word.Len() {
            tokens = append(tokens, strings.ToUpper(word.String()))
            word.Reset()
            literalWords++
        }
    }

    for index, character := range characters {
        switch {
        case '*' == character:
            closeWord()
            if 0 < len(tokens) && secretNameWildcard == tokens[len(tokens)-1] {
                return nil, "two wildcards stand next to each other"
            }

            tokens = append(tokens, secretNameWildcard)
            separatorPending = false
        case true == isSecretNameSeparator(character):
            closeWord()
            if 0 == len(tokens) || true == separatorPending {
                return nil, "a separator stands without a word on one side"
            }

            separatorPending = true
        case true == unicode.IsLetter(character):
            if true == isCamelCaseBoundary(characters, index, acronymBoundary) {
                closeWord()
            }

            word.WriteRune(character)
            separatorPending = false
        default:
            return nil, "only letters, _, ., - and * are allowed, a digit separating the words of a name"
        }
    }

    closeWord()

    if true == separatorPending {
        return nil, "a separator stands without a word on one side"
    }

    if 0 == literalWords {
        return nil, "the pattern names no word"
    }

    return tokens, ""
}

/* a public name exempts the parameter it names and the declared key feeding it, or the key it names and the parameter that key feeds */
func (instance *Configuration) isPublicLocked(name string, isEnvironmentKey bool) bool {
    if true == instance.publicNames[name] {
        return true
    }

    if true == isEnvironmentKey {
        declared, isDeclared := instance.declaredEnvironmentKeys[name]

        return true == isDeclared && true == instance.publicNames[declared.declaration.Parameter]
    }

    feedingKey, isFed := instance.declaredEnvironmentParameters[name]

    return true == isFed && true == instance.publicNames[feedingKey]
}

func (instance *Configuration) matchesSecretNamePatternLocked(name string) bool {
    for _, pattern := range instance.secretNamePatterns {
        if true == pattern.matches(name) {
            return true
        }
    }

    return false
}

func (instance *Configuration) secretByNameLocked(name string, isEnvironmentKey bool) bool {
    if true == instance.isPublicLocked(name, isEnvironmentKey) {
        return false
    }

    if true == instance.matchesSecretNamePatternLocked(name) {
        return true
    }

    if true == isEnvironmentKey {
        return false
    }

    /* an overridden parameter does not read its key, so the key's name marks it as Secret: true does */
    feedingKey, isFed := instance.declaredEnvironmentParameters[name]

    return true == isFed && true == instance.isOverriddenLocked(name) && true == instance.matchesSecretNamePatternLocked(feedingKey)
}

func (instance *Configuration) markEnvironmentKeySecretByNameLocked(key string) {
    if false == instance.secretByNameLocked(key, true) || true == instance.secretEnvironmentKeys[key] {
        return
    }

    instance.propagateEnvironmentKeySecretMarkLocked(key)
}

func (instance *Configuration) markParameterSecretByNameLocked(name string) {
    if false == instance.secretByNameLocked(name, false) {
        return
    }

    parameter := instance.getInternalParameter(name)
    if nil == parameter || true == parameter.isSecret.Load() {
        return
    }

    parameter.isSecret.Store(true)
    instance.propagateSecretMarkLocked(name)
}

/* MarkPublic exempts a name from the secret name patterns, a parameter with the declared environment key feeding it or a key with the parameter it feeds, whenever the name is registered or declared, withdrawing what a pattern mark alone carried to their readers; an explicit mark, or one carried from a secret the parameter reads, stands. It answers whether the name names a registered parameter or a known environment key, and panics once the application serves. */
func (instance *Configuration) MarkPublic(name string) bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.serving.Load() {
        exception.Panic(
            exception.NewError(
                "cannot mark a name public once the application has begun serving",
                exceptioncontract.Context{
                    "name": name,
                },
                nil,
            ),
        )
    }

    if nil == instance.publicNames {
        instance.publicNames = make(map[string]bool)
    }

    instance.publicNames[name] = true

    instance.rebuildSecretMarksLocked()

    return instance.namesParameterOrEnvironmentKeyLocked(name)
}

func (instance *Configuration) namesParameterOrEnvironmentKeyLocked(name string) bool {
    if nil != instance.getInternalParameter(name) {
        return true
    }

    if _, isDeclared := instance.declaredEnvironmentKeys[name]; true == isDeclared {
        return true
    }

    if nil == instance.environment {
        return false
    }

    _, isSet := instance.environment.values[name]

    return isSet
}

/* the marks are derived again from their seeds, the explicit ones and every name a pattern matches, into a new set; only a mark that changes is written, so a reader never sees a standing mark withdrawn */
func (instance *Configuration) rebuildSecretMarksLocked() {
    marks := &rebuiltSecretMarks{
        parameters:      make(map[string]bool),
        environmentKeys: make(map[string]bool),
    }

    markedParameters := make([]string, 0)
    for name := range instance.parameters {
        if true == instance.explicitSecretParameters[name] || true == instance.secretByNameLocked(name, false) {
            marks.markParameter(name)
            markedParameters = append(markedParameters, name)
        }
    }

    /* an explicit key is a declared one or a key of the .env artifacts */
    candidateKeys := make(map[string]bool)
    for key := range instance.declaredEnvironmentKeys {
        candidateKeys[key] = true
    }
    if nil != instance.environment {
        for key := range instance.environment.values {
            candidateKeys[key] = true
        }
    }

    markedKeys := make([]string, 0)
    for key := range candidateKeys {
        if true == instance.explicitSecretEnvironmentKeys[key] || true == instance.secretByNameLocked(key, true) {
            marks.markEnvironmentKey(key)
            markedKeys = append(markedKeys, key)
        }
    }

    instance.propagateSecretMarksLocked(marks, markedParameters, markedKeys)

    for name, parameter := range instance.parameters {
        if marks.parameters[name] != parameter.isSecret.Load() {
            parameter.isSecret.Store(marks.parameters[name])
        }
    }

    instance.secretEnvironmentKeys = marks.environmentKeys
}

type rebuiltSecretMarks struct {
    parameters      map[string]bool
    environmentKeys map[string]bool
}

func (instance *rebuiltSecretMarks) isParameterMarked(name string) bool {
    return instance.parameters[name]
}

func (instance *rebuiltSecretMarks) markParameter(name string) {
    instance.parameters[name] = true
}

func (instance *rebuiltSecretMarks) markEnvironmentKey(key string) bool {
    if true == instance.environmentKeys[key] {
        return false
    }

    instance.environmentKeys[key] = true

    return true
}

func (instance *Configuration) recordExplicitSecretParameterLocked(name string) {
    if nil == instance.explicitSecretParameters {
        instance.explicitSecretParameters = make(map[string]bool)
    }

    instance.explicitSecretParameters[name] = true
}

func (instance *Configuration) recordExplicitSecretEnvironmentKeyLocked(key string) {
    if nil == instance.explicitSecretEnvironmentKeys {
        instance.explicitSecretEnvironmentKeys = make(map[string]bool)
    }

    instance.explicitSecretEnvironmentKeys[key] = true
}

/* at construction, over the framework's keys and parameters and every key of the .env artifacts, in name order */
func (instance *Configuration) markRegisteredSecretNames() {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    keys := make([]string, 0)
    for key := range instance.declaredEnvironmentKeys {
        keys = append(keys, key)
    }
    if nil != instance.environment {
        for key := range instance.environment.values {
            if _, isDeclared := instance.declaredEnvironmentKeys[key]; false == isDeclared {
                keys = append(keys, key)
            }
        }
    }
    sort.Strings(keys)

    for _, key := range keys {
        instance.markEnvironmentKeySecretByNameLocked(key)
    }

    names := make([]string, 0, len(instance.parameters))
    for name := range instance.parameters {
        names = append(names, name)
    }
    sort.Strings(names)

    for _, name := range names {
        instance.markParameterSecretByNameLocked(name)
    }
}
