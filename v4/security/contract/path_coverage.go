package contract

/* PathClaimer is a firewall matcher whose reach is known at boot. Implement it only when the matcher selects by the path alone: ClaimsPath answers, for a request path as the router spells it, what Matches answers for every request on that path, since the boot refuses a door and judges a path's cover by it. A matcher that also reads the host, the method or a header is no PathClaimer. */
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

/* PathCoverage is the verdict and what decided it. Firewall names the firewall whose control decides, empty when the global control does; for PathCoverageUnknown it names the first firewall whose matcher is no PathClaimer. RuleIndex is the deciding rule's index in that control and RulePublicAccess whether it is PUBLIC_ACCESS, both meaningful only when RuleMatched. */
type PathCoverage struct {
    Verdict          PathCoverageVerdict
    Firewall         string
    RuleMatched      bool
    RuleIndex        int
    RulePublicAccess bool
}
