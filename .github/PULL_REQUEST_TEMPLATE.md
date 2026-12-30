# Summary

What does this change do, and why?

# Version line

- [ ] v4 (release candidate since the 2026-12-15 freeze: defect repairs and marked freeze exceptions only until `v4.0.0`)
- [ ] v3 (new features up to v3.14.0, fixes)
- [ ] v2 (patch-level defect / security fix only)
- [ ] v1 (patch-level defect / security fix only)

New features go to **v3 only**, up to v3.14.0, its last feature release; after it they target v4. Back-port a fix to v1/v2 only when the defect is observable there and the fix fits a patch release — no new public symbols, no signature changes, nothing breaking. See [`CONTRIBUTING.md`](../CONTRIBUTING.md#versioning-and-where-to-make-changes).

# Checklist

- [ ] Change is scoped to one logical change-set.
- [ ] Tests added or updated for behavioural changes.
- [ ] Verified under the full build-tag matrix (see [`CONTRIBUTING.md`](../CONTRIBUTING.md#build-tags-and-verification-matrix)).
- [ ] Documentation updated where behavior, invariants, or public APIs changed.
- [ ] `CHANGELOG.md` updated for each affected version line.
- [ ] I did not attempt to consolidate or de-duplicate the v1/v2/v3/v4 module lines.
