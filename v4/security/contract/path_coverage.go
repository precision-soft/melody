package contract

/* PathClaimer is a firewall matcher whose reach is known at boot, selecting by the path alone. */
type PathClaimer interface {
    ClaimsPath(path string) bool
}

/* PathCoverageVerdict is what the compiled security configuration states at boot about one path; the zero value is PathUncovered. */
type PathCoverageVerdict uint8

const (
    /* PathUncovered: no rule decides the path, or the rule that decides it is a PUBLIC_ACCESS fallback over every path the control answers, which judges no path in particular. */
    PathUncovered PathCoverageVerdict = iota
    /* PathCovered: the access rule that decides the path names it, a PUBLIC_ACCESS rule included, since naming it public is a decision. */
    PathCovered
    /* PathCoverageUnknown: a firewall whose matcher is no PathClaimer may select the path before any firewall that claims it, so the deciding control is not known at boot. */
    PathCoverageUnknown
)

/* PathCoverage is the boot verdict on a path's cover and what decided it; see .documentation/package/SECURITY.md. */
type PathCoverage struct {
    Verdict          PathCoverageVerdict
    Firewall         string
    RuleMatched      bool
    RuleIndex        int
    RulePublicAccess bool
}
