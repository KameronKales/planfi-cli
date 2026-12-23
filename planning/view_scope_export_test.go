package planning

// AuditDomainScopeDispositionSnapshot is a test-only read-only snapshot of an
// auditDomainScopeDisposition entry used by package planning_test to enforce
// exhaustive registry invariants without expanding the exported planning API.
type AuditDomainScopeDispositionSnapshot struct {
	Defined               bool
	Allow                 bool
	OmittedToken          string
	EffectiveOmittedToken string
}

// AuditDomainScopeDispositionTableForTest returns a freshly allocated copy of
// auditDomainScopeDispositions keyed by domain ID and restricted ViewScope.
func AuditDomainScopeDispositionTableForTest() map[string]map[ViewScope]AuditDomainScopeDispositionSnapshot {
	out := make(map[string]map[ViewScope]AuditDomainScopeDispositionSnapshot, len(auditDomainScopeDispositions))
	for domain, policy := range auditDomainScopeDispositions {
		perScope := make(map[ViewScope]AuditDomainScopeDispositionSnapshot, len(allViewScopes)-1)
		for _, scope := range allViewScopes {
			if scope == ViewScopeFull {
				continue
			}
			disp, ok := policy.forScope(scope)
			if !ok {
				continue
			}
			perScope[scope] = AuditDomainScopeDispositionSnapshot{
				Defined:               disp.defined,
				Allow:                 disp.allow,
				OmittedToken:          disp.omittedToken,
				EffectiveOmittedToken: disp.effectiveOmittedToken(domain),
			}
		}
		out[domain] = perScope
	}
	return out
}
