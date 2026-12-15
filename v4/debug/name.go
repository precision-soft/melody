package debug

/* ContainerCommandName is the name the command registers under */
const ContainerCommandName = "debug:container"

/* ContainerSweepNotBuiltNeedsRequest is the reason the --build sweep gives a scoped registration that needs a request-phase service, which a console run cannot answer: it is listed as not built and counts as no failure. */
const ContainerSweepNotBuiltNeedsRequest = "not built: needs a request"

/* ContainerSweepNotBuiltPhaseValueNotInstalled is the reason the --build sweep gives a scoped registration that needs a phase service the console run is allowed to hold but did not install, the security context of a run that set none: it is listed as not built and counts as no failure. */
const ContainerSweepNotBuiltPhaseValueNotInstalled = "not built: needs a phase value the run did not install"

/* EventCommandName is the name the command registers under */
const EventCommandName = "debug:events"

/* MiddlewareCommandName is the name the command registers under */
const MiddlewareCommandName = "debug:middleware"

/* ParameterCommandRevealFlagName is the flag that prints a secret parameter's value in clear, refused outside the development environment */
const ParameterCommandRevealFlagName = "reveal"

/* ParameterCommandName is the name the command registers under */
const ParameterCommandName = "debug:parameters"

/* RouterCommandName is the name the command registers under */
const RouterCommandName = "debug:router"

/* VersionCommandName is the name the command registers under */
const VersionCommandName = "debug:version"
