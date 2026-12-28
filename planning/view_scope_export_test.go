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

// FieldGroupScopeDispositionSnapshot is a test-only read-only snapshot of a
// fieldGroupScopePolicy entry used by package planning_test to enforce
// exhaustive VisibilityFieldGroup registry invariants.
type FieldGroupScopeDispositionSnapshot struct {
	OmittedToken string
	Allowed      map[ViewScope]bool
}

// FieldGroupScopeDispositionTableForTest returns a freshly allocated copy of
// fieldGroupScopeDispositions keyed by VisibilityFieldGroup.
func FieldGroupScopeDispositionTableForTest() map[VisibilityFieldGroup]FieldGroupScopeDispositionSnapshot {
	out := make(map[VisibilityFieldGroup]FieldGroupScopeDispositionSnapshot, len(fieldGroupScopeDispositions))
	for fg, policy := range fieldGroupScopeDispositions {
		allowed := make(map[ViewScope]bool, len(allViewScopes))
		for _, scope := range allViewScopes {
			allowed[scope] = policy.allowsPreset(scope)
		}
		out[fg] = FieldGroupScopeDispositionSnapshot{
			OmittedToken: policy.omittedToken,
			Allowed:      allowed,
		}
	}
	return out
}

// NonAuditDomainScopeDispositionTableForTest returns a freshly allocated copy
// of nonAuditDomainScopeDispositions keyed by domain ID and restricted ViewScope.
func NonAuditDomainScopeDispositionTableForTest() map[string]map[ViewScope]AuditDomainScopeDispositionSnapshot {
	out := make(map[string]map[ViewScope]AuditDomainScopeDispositionSnapshot, len(nonAuditDomainScopeDispositions))
	for domain, policy := range nonAuditDomainScopeDispositions {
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
