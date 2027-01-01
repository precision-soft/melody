package pipeline

import (
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* MiddlewareFactory builds a middleware against the booted kernel; an error refuses the build, naming the middleware. */
type MiddlewareFactory func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error)

/* HttpMiddlewareDefinition is one middleware of the pipeline as the builder orders it. Name and Factory are required: an empty Name is refused when the builder takes the definition, a nil Factory at Build. The builder copies the lists when it takes the definition. */
type HttpMiddlewareDefinition struct {
    Name string

    /* Priority orders the pipeline, the higher first and so the further out, as RouteOptions.Priority and ListenerConfig.Priority; equal priorities keep registration order. */
    Priority int

    /* Before and After name the middlewares this one is placed ahead of or behind, beyond its priority. */
    Before []string

    After []string

    /* Groups are the pipelines the definition belongs to; nil or empty belongs to every pipeline. */
    Groups []string

    /* EnabledEnvironments restricts the definition to the named environments; nil or empty enables it everywhere. */
    EnabledEnvironments []string

    Factory MiddlewareFactory

    /* ReplaceExisting lets this definition take the place of the one earlier definition of the same Name the environment and the group admit; with none earlier it is admitted as a single definition; refused beside AllowDuplicates, and over a Name admitted more than once. */
    ReplaceExisting bool

    /* AllowDuplicates admits another definition of the Name beside this one. Every definition of a Name the environment and the group admit must agree on it, in either order: all allowing run side by side, all single keep the earliest, and a disagreement is refused at Build and Describe. */
    AllowDuplicates bool

    /* FunctionName is the function a description names for this definition, the middleware or the factory that builds it, captured at registration so a description needs no factory run; "" when the registrar did not declare it. */
    FunctionName string

    /* Module is the name of the module that registered the definition, "the application" for the application's own registrations, "" when the registrar declared none; a refusal of the definition names it. */
    Module string
}

/* definitionContext answers the context a refusal of the definition carries: its name, and its module when one registered it. */
func definitionContext(definition *HttpMiddlewareDefinition) exceptioncontract.Context {
    context := exceptioncontract.Context{
        "middlewareName": definition.Name,
    }

    if "" != definition.Module {
        context["moduleName"] = definition.Module
    }

    return context
}

func copyDefinitionList(values []string) []string {
    if nil == values {
        return nil
    }

    return append(make([]string, 0, len(values)), values...)
}
