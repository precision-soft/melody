package version

/* buildVersion is set at build time through -ldflags. */
var buildVersion = "v4.0.0-rc.2"

func BuildVersion() string {
    return buildVersion
}
