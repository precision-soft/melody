package logging

import (
    "log"
    "strings"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* causeChainDefaultDepth is the cause chain depth of a logger that does not report one, and the default of the config fields that set it. */
const causeChainDefaultDepth = exception.DefaultCauseChainDepth

func causeChainDepthRule(name string) bound.Rule[int] {
    return bound.Rule[int]{
        Name:    name,
        Default: causeChainDefaultDepth,
        Minimum: 1,
    }
}

/* loggerCauseChainDepth answers the logger's CauseChainDepth, and 8 for a nil or typed-nil logger, which LogError accepts. */
func loggerCauseChainDepth(logger loggingcontract.Logger) int {
    if true == exception.IsNil(logger) {
        return causeChainDefaultDepth
    }

    return logger.CauseChainDepth()
}

/* LogError writes one record for the error, or none when it is nil, a typed nil or already logged; the mark is read at the depth exception.MarkLogged writes it. A top-level *exception.Error contributes its own level, message and context, while any other error is logged at error level under its full message, with the nearest provider's context and its cause chain; either chain is written to the logger's CauseChainDepth. A nil logger falls back to the standard library's log package, its default logger writing the level, the message and the context as one text line. */
func LogError(logger loggingcontract.Logger, err error) {
    if true == exception.IsNil(err) {
        return
    }

    /* a foreign Unwrap, As or AlreadyLogged that panics would pass the recovery */
    if true == exception.IsAlreadyLogged(err) {
        return
    }

    exceptionValue, isTopException := err.(*exception.Error)
    if true == isTopException {
        levelUpper := strings.ToUpper(string(exceptionValue.Level()))
        enrichedContext := enrichContextWithCause(exceptionValue, loggerCauseChainDepth(logger))

        if true == exception.IsNil(logger) {
            /* this fallback writes through the raw standard logger, so keeping one record on one line is its own duty */
            if 0 < len(enrichedContext) {
                log.Printf("[%s] %s context=%v", levelUpper, internal.EscapeControlCharacters(internal.RedactUrlUserInfoInText(exceptionValue.Message())), internal.EscapeControlCharacters(internal.RedactUrlUserInfoInText(renderTextValue(enrichedContext))))
            } else {
                log.Printf("[%s] %s", levelUpper, internal.EscapeControlCharacters(internal.RedactUrlUserInfoInText(exceptionValue.Message())))
            }

            return
        }

        logger.Log(exceptionValue.Level(), exceptionValue.Message(), enrichedContext)
        return
    }

    /* a foreign depth below one reads as one link, as BuildCauseChain reads it, so a recovery handler never reaches LogContext's refusal */
    causeChainDepth := loggerCauseChainDepth(logger)
    if 1 > causeChainDepth {
        causeChainDepth = 1
    }

    /* the message is rendered with the context under a recover: this path runs from the recovery handlers, where Error() may dereference the very nil that caused the panic */
    enrichedContext := exception.LogContext(err, exception.LogContextOptions{CauseChainDepth: causeChainDepth})
    renderedMessage, isRendered := enrichedContext["error"].(string)
    if false == isRendered || "" == renderedMessage {
        renderedMessage = "the error message could not be rendered"
    }

    delete(enrichedContext, "error")

    if true == exception.IsNil(logger) {
        if 0 < len(enrichedContext) {
            log.Printf("[ERROR] %s context=%v", internal.EscapeControlCharacters(internal.RedactUrlUserInfoInText(renderedMessage)), internal.EscapeControlCharacters(internal.RedactUrlUserInfoInText(renderTextValue(enrichedContext))))
        } else {
            log.Printf("[ERROR] %s", internal.EscapeControlCharacters(internal.RedactUrlUserInfoInText(renderedMessage)))
        }

        return
    }

    logger.Error(renderedMessage, enrichedContext)
}

func IsValidLevel(value loggingcontract.Level) bool {
    return loggingcontract.LevelDebug == value ||
        loggingcontract.LevelInfo == value ||
        loggingcontract.LevelWarning == value ||
        loggingcontract.LevelError == value ||
        loggingcontract.LevelEmergency == value
}

func priorityForLevel(level loggingcontract.Level) int {
    switch level {
    case loggingcontract.LevelDebug:
        return 0
    case loggingcontract.LevelInfo:
        return 1
    case loggingcontract.LevelWarning:
        return 2
    case loggingcontract.LevelError:
        return 3
    case loggingcontract.LevelEmergency:
        return 4
    default:
        return 0
    }
}

func enrichContextWithCause(exceptionValue *exception.Error, causeChainDepth int) exceptioncontract.Context {
    context := exceptionValue.Context()
    if nil == context {
        context = exceptioncontract.Context{}
    }

    /* a typed-nil cause is the nil its producer meant, and BuildCauseChain answers an empty chain for it */
    causeErr := exceptionValue.CauseErr()
    if true == exception.IsNil(causeErr) {
        return context
    }

    _, hasCause := context["cause"]
    _, hasCauseChain := context["causeChain"]

    /* a non-nil cause always yields at least its own link, whatever the depth */
    causeChain := exception.BuildCauseChain(causeErr, causeChainDepth)
    if false == hasCause {
        context["cause"] = causeChain[0]
    }
    if false == hasCauseChain {
        context["causeChain"] = causeChain
    }

    _, hasCauseContextChain := context["causeContextChain"]
    if false == hasCauseContextChain {
        causeContextChain := exception.BuildCauseContextChain(causeErr, causeChainDepth)
        if 0 < len(causeContextChain) {
            context["causeContextChain"] = causeContextChain
        }
    }

    return context
}
