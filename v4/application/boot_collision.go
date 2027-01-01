package application

import (
    "fmt"
    goruntime "runtime"
    "sort"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal/routeseam"
)

const (
    bootCollisionKindModule            = "module"
    bootCollisionKindService           = "service"
    bootCollisionKindServiceType       = "serviceType"
    bootCollisionKindScopedService     = "scopedService"
    bootCollisionKindScopedServiceType = "scopedServiceType"
    bootCollisionKindParameter         = "parameter"
    bootCollisionKindConfiguration     = "configuration"
    bootCollisionKindCliCommand        = "cliCommand"
    bootCollisionKindFirewallDoorRoute = "firewallDoorRoute"
)

/* bootCollision is one duplicate registration recorded during the boot window, so every collision surfaces in one report. The origin carries the registration call site, or for a collision found inside a boot phase the nearest frame outside the framework, since the stack does not show it when the report panics. */
type bootCollision struct {
    kind   string
    name   string
    origin string
    /* registeredAs is the spelling already registered when it differs from name, so the report names both modules */
    registeredAs string
}

/* recordBootCollision defers a duplicate registration to the aggregated report that Boot raises. */
func (instance *Application) recordBootCollision(kind string, name string) {
    instance.bootCollisions = append(instance.bootCollisions, bootCollision{
        kind:   kind,
        name:   name,
        origin: callerOrigin(),
    })
}

/* recordModuleCollision defers a duplicate module to the aggregated report with the spelling already registered, so a name differing only by case names both modules. */
func (instance *Application) recordModuleCollision(moduleName string, registeredName string) {
    instance.bootCollisions = append(instance.bootCollisions, bootCollision{
        kind:         bootCollisionKindModule,
        name:         moduleName,
        origin:       callerOrigin(),
        registeredAs: registeredName,
    })
}

/* panicOnBootCollisions raises one error naming every duplicate registration recorded during boot; it runs after the cli boot phase, when every registration channel, the http routes included, has run. */
func (instance *Application) panicOnBootCollisions() {
    if 0 == len(instance.bootCollisions) {
        return
    }

    collisions := make([]string, 0, len(instance.bootCollisions))
    for _, collision := range instance.bootCollisions {
        collisions = append(collisions, collision.describe())
    }

    sort.Strings(collisions)

    exception.Panic(
        exception.NewError(
            "duplicate registrations detected at boot: "+describeCollisions(collisions),
            exceptioncontract.Context{
                "collisionCount": len(collisions),
                "collisions":     collisions,
            },
            nil,
        ),
    )
}

/* describeCollisions names the first ones in the message, since a terminal prints no context */
func describeCollisions(collisions []string) string {
    const named = 3
    if named >= len(collisions) {
        return strings.Join(collisions, "; ")
    }

    return fmt.Sprintf("%s; and %d more", strings.Join(collisions[:named], "; "), len(collisions)-named)
}

func (instance bootCollision) describe() string {
    if "" == instance.registeredAs || instance.name == instance.registeredAs {
        return fmt.Sprintf("%s %q registered at %s", instance.kind, instance.name, instance.origin)
    }

    return fmt.Sprintf("%s %q registered at %s, already registered as %q", instance.kind, instance.name, instance.origin, instance.registeredAs)
}

/* refuseDuplicateModules raises the report at the start of Boot when a module was registered twice: the duplicate booted nothing, so a phase that panics over what it would have wired must not be the only record the process leaves */
func (instance *Application) refuseDuplicateModules() {
    for _, collision := range instance.bootCollisions {
        if bootCollisionKindModule == collision.kind {
            instance.panicOnBootCollisions()

            return
        }
    }
}

/* armRouteCollisionRecorder points the route registry's duplicate refusals at the aggregated report for the boot window; the registry hands over its own kind constants, so the report distinguishes a dispatch-identical route from a name claimed twice. */
func (instance *Application) armRouteCollisionRecorder() {
    installer, isInstaller := instance.routeRegistry.(routeseam.BootCollisionRecorderInstaller)
    if false == isInstaller {
        return
    }

    installer.InstallBootCollisionRecorder(routeseam.NewToken(), instance.recordBootCollision)
}

func (instance *Application) disarmRouteCollisionRecorder() {
    installer, isInstaller := instance.routeRegistry.(routeseam.BootCollisionRecorderInstaller)
    if false == isInstaller {
        return
    }

    installer.InstallBootCollisionRecorder(routeseam.NewToken(), nil)
}

/* callerOrigin names the first stack frame outside the framework's own registration plumbing; a fixed frame count would name whichever delegation layer sits in between. */
func callerOrigin() string {
    programCounters := make([]uintptr, 32)
    frameCount := goruntime.Callers(2, programCounters)

    frames := goruntime.CallersFrames(programCounters[:frameCount])

    fallbackOrigin := "unknown"
    isFirstFrame := true

    for {
        frame, more := frames.Next()
        if "" == frame.File {
            break
        }

        if true == isFirstFrame {
            fallbackOrigin = fmt.Sprintf("%s:%d", frame.File, frame.Line)
            isFirstFrame = false
        }

        if false == isRegistrationPlumbingFrame(frame.Function) {
            return fmt.Sprintf("%s:%d", frame.File, frame.Line)
        }

        if false == more {
            break
        }
    }

    return fallbackOrigin
}

var registrationPlumbingFramePrefixes = []string{
    "github.com/precision-soft/melody/v4/application.(*Application).",
    "github.com/precision-soft/melody/v4/application.callerOrigin",
    "github.com/precision-soft/melody/v4/container.",
    /* a duplicate route records from inside the router's registration path, so the origin would otherwise name the route registry instead of the module hook */
    "github.com/precision-soft/melody/v4/http.",
}

func isRegistrationPlumbingFrame(functionName string) bool {
    for _, prefix := range registrationPlumbingFramePrefixes {
        if true == strings.HasPrefix(functionName, prefix) {
            return true
        }
    }

    return false
}
