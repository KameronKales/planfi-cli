package factorycontrol

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// DecompositionPlan is the structured output of the Capability Decomposition Agent.
type DecompositionPlan struct {
	CapabilityIssue           int               `json:"capability_issue"`
	PlanVersion               int               `json:"plan_version,omitempty"`
	SharedContracts           []string          `json:"shared_contracts,omitempty"`
	RequiredIntegrations      []string          `json:"required_integrations,omitempty"`
	IntegrationOwners         map[string]string `json:"integration_owners,omitempty"`
	Slices                    []PlannedSlice    `json:"slices"`
	RequiresIndependentReview bool              `json:"requires_independent_review,omitempty"`
	ReviewVerdict             string            `json:"review_verdict,omitempty"`
}

// PlannedSlice describes one independently shippable vertical slice.
type PlannedSlice struct {
	Key                string            `json:"key"`
	Title              string            `json:"title"`
	Outcome            string            `json:"outcome"`
	Scope              string            `json:"scope"`
	ParentCapability   int               `json:"parent_capability"`
	AcceptanceCriteria []string          `json:"acceptance_criteria"`
	SharedContracts    []string          `json:"shared_contracts,omitempty"`
	ContractVersions   map[string]string `json:"contract_versions,omitempty"`
	DependsOn          []string          `json:"depends_on,omitempty"`
	RequiredTests      []string          `json:"required_tests"`
	OutOfScope         []string          `json:"out_of_scope,omitempty"`
	SatisfiesCriteria  []string          `json:"satisfies_criteria"`
	Complexity         string            `json:"complexity,omitempty"`
}

// DecompositionError describes a single deterministic validation failure.
type DecompositionError struct {
	Code    string `json:"code"`
	Slice   string `json:"slice,omitempty"`
	Message string `json:"message"`
}

// DecompositionValidationResult is the deterministic validation verdict for a plan.
type DecompositionValidationResult struct {
	Valid                     bool                 `json:"valid"`
	CapabilityIssue           int                  `json:"capability_issue"`
	RequiresIndependentReview bool                 `json:"requires_independent_review"`
	IndependentReviewReason   string               `json:"independent_review_reason,omitempty"`
	TopologicalOrder          []string             `json:"topological_order,omitempty"`
	UncoveredCriteria         []string             `json:"uncovered_criteria,omitempty"`
	ArchApproval              *ArchApprovalResult  `json:"arch_approval,omitempty"`
	Errors                    []DecompositionError `json:"errors,omitempty"`
}

// ChildIssueSpec is an idempotent GitHub issue creation payload for a planned slice.
type ChildIssueSpec struct {
	SliceKey         string   `json:"slice_key"`
	ParentCapability int      `json:"parent_capability"`
	Title            string   `json:"title"`
	Body             string   `json:"body"`
	Labels           []string `json:"labels"`
	DependsOnKeys    []string `json:"depends_on_keys,omitempty"`
}

// MaterializationPlan lists which child issues must be created and which already exist.
type MaterializationPlan struct {
	CapabilityIssue int              `json:"capability_issue"`
	ToCreate        []ChildIssueSpec `json:"to_create,omitempty"`
	AlreadyExists   map[string]int   `json:"already_exists,omitempty"`
}

// ValidateDecomposition deterministically validates a DecompositionPlan against
// its parent capability (including mandatory independent architecture approval)
// before child issues may be materialized or dispatched.
func ValidateDecomposition(parent Issue, plan DecompositionPlan) DecompositionValidationResult {
	return ValidateDecompositionWithOptions(parent, plan, ArchApprovalOptions{})
}

// ValidateDecompositionWithOptions validates a DecompositionPlan with explicit
// architecture-approval verification options (ADR root, spec author, expected group).
func ValidateDecompositionWithOptions(parent Issue, plan DecompositionPlan, opts ArchApprovalOptions) DecompositionValidationResult {
	res := DecompositionValidationResult{
		CapabilityIssue: parent.Number,
	}

	archRes := ValidateArchApproval(parent, opts)
	res.ArchApproval = &archRes
	if archRes.GateRequired && !archRes.Approved {
		res.Errors = append(res.Errors, archApprovalToDecompError(archRes))
	}

	if plan.CapabilityIssue != 0 && parent.Number != 0 && plan.CapabilityIssue != parent.Number {
		res.Errors = append(res.Errors, DecompositionError{
			Code:    "parent_mismatch",
			Message: fmt.Sprintf("plan targets capability #%d, expected #%d", plan.CapabilityIssue, parent.Number),
		})
	}
	if len(plan.Slices) == 0 {
		res.Errors = append(res.Errors, DecompositionError{
			Code:    "empty_plan",
			Message: "decomposition plan must contain at least one slice",
		})
		res.Valid = false
		return res
	}

	// Track keys, normalized titles, scopes, and contract versions.
	sliceByKey := make(map[string]PlannedSlice, len(plan.Slices))
	seenTitles := make(map[string]string, len(plan.Slices))
	seenScopes := make(map[string]string, len(plan.Slices))
	contractVersions := make(map[string]map[string]string) // contract -> version -> first slice key
	coveredAC := make(map[string]bool)

	for i, s := range plan.Slices {
		key := strings.TrimSpace(s.Key)
		if key == "" {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "missing_slice_key",
				Message: fmt.Sprintf("slice at index %d has empty key", i),
			})
			continue
		}
		if _, dup := sliceByKey[key]; dup {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "duplicate_responsibility",
				Slice:   key,
				Message: fmt.Sprintf("duplicate slice key %q", key),
			})
			continue
		}
		sliceByKey[key] = s

		if s.ParentCapability != 0 && parent.Number != 0 && s.ParentCapability != parent.Number {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "parent_mismatch",
				Slice:   key,
				Message: fmt.Sprintf("slice %q references parent #%d, expected #%d", key, s.ParentCapability, parent.Number),
			})
		}

		normTitle := normalizeTextKey(s.Title)
		if normTitle == "" {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "missing_title",
				Slice:   key,
				Message: fmt.Sprintf("slice %q has empty title", key),
			})
		} else if prev, dup := seenTitles[normTitle]; dup {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "duplicate_responsibility",
				Slice:   key,
				Message: fmt.Sprintf("slice %q duplicates title of slice %q", key, prev),
			})
		} else {
			seenTitles[normTitle] = key
		}

		normScope := normalizeTextKey(s.Scope)
		if normScope != "" {
			if prev, dup := seenScopes[normScope]; dup {
				res.Errors = append(res.Errors, DecompositionError{
					Code:    "duplicate_responsibility",
					Slice:   key,
					Message: fmt.Sprintf("slice %q duplicates implementation scope of slice %q", key, prev),
				})
			} else {
				seenScopes[normScope] = key
			}
		}

		// Rule: child tickets must have an independently verifiable outcome and acceptance criteria.
		if strings.TrimSpace(s.Outcome) == "" {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "missing_outcome",
				Slice:   key,
				Message: fmt.Sprintf("slice %q has no independently verifiable outcome", key),
			})
		}
		if len(s.AcceptanceCriteria) == 0 {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "missing_acceptance_criteria",
				Slice:   key,
				Message: fmt.Sprintf("slice %q has no slice-level acceptance criteria", key),
			})
		}

		// Rule: required test cases must be present.
		if len(s.RequiredTests) == 0 {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "missing_test_requirements",
				Slice:   key,
				Message: fmt.Sprintf("slice %q specifies no required test cases", key),
			})
		}

		for _, ac := range s.SatisfiesCriteria {
			ac = strings.TrimSpace(ac)
			if ac != "" {
				coveredAC[ac] = true
			}
		}

		// Rule: detect unresolved shared contract conflicts across slices.
		for contract, version := range s.ContractVersions {
			cKey := strings.TrimSpace(contract)
			vVal := strings.TrimSpace(version)
			if cKey == "" || vVal == "" {
				continue
			}
			if contractVersions[cKey] == nil {
				contractVersions[cKey] = map[string]string{vVal: key}
				continue
			}
			if _, ok := contractVersions[cKey][vVal]; !ok {
				var existingVers []string
				for ev, ek := range contractVersions[cKey] {
					existingVers = append(existingVers, fmt.Sprintf("%s (slice %s)", ev, ek))
				}
				sort.Strings(existingVers)
				res.Errors = append(res.Errors, DecompositionError{
					Code:    "contract_conflict",
					Slice:   key,
					Message: fmt.Sprintf("unresolved shared contract conflict for %q: slice %q specifies %q, conflicts with %s", cKey, key, vVal, strings.Join(existingVers, ", ")),
				})
				contractVersions[cKey][vVal] = key
			}
		}
	}

	// Rule: undefined dependencies and self-dependencies.
	for _, s := range plan.Slices {
		key := strings.TrimSpace(s.Key)
		if key == "" {
			continue
		}
		for _, dep := range s.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == key {
				res.Errors = append(res.Errors, DecompositionError{
					Code:    "circular_dependency",
					Slice:   key,
					Message: fmt.Sprintf("slice %q depends on itself", key),
				})
				continue
			}
			if _, ok := sliceByKey[dep]; !ok {
				res.Errors = append(res.Errors, DecompositionError{
					Code:    "undefined_dependency",
					Slice:   key,
					Message: fmt.Sprintf("slice %q depends on undefined slice %q", key, dep),
				})
			}
		}
	}

	// Rule: circular dependency detection via Kahn's topological sort.
	order, cyclic := topologicalSortSlices(plan.Slices, sliceByKey)
	if len(cyclic) > 0 {
		sort.Strings(cyclic)
		res.Errors = append(res.Errors, DecompositionError{
			Code:    "circular_dependency",
			Message: fmt.Sprintf("circular dependency detected involving slices: %s", strings.Join(cyclic, ", ")),
		})
	} else {
		res.TopologicalOrder = order
	}

	// Rule: every required non-deferred parent acceptance criterion must be covered.
	meta := ResolveCapabilityMeta(parent)
	if meta != nil {
		for _, ac := range meta.AcceptanceCriteria {
			if !ac.Required || ac.Deferred {
				continue
			}
			if !coveredAC[ac.ID] {
				res.UncoveredCriteria = append(res.UncoveredCriteria, ac.ID)
				res.Errors = append(res.Errors, DecompositionError{
					Code:    "missing_ac_coverage",
					Message: fmt.Sprintf("parent acceptance criterion %s (%s) is not covered by any slice", ac.ID, ac.Description),
				})
			}
		}
		sort.Strings(res.UncoveredCriteria)
	}

	// Rule: unowned integration requirements.
	for _, req := range plan.RequiredIntegrations {
		req = strings.TrimSpace(req)
		if req == "" {
			continue
		}
		owner := strings.TrimSpace(plan.IntegrationOwners[req])
		if owner == "" {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "unowned_integration",
				Message: fmt.Sprintf("integration requirement %q has no owning slice", req),
			})
			continue
		}
		if _, ok := sliceByKey[owner]; !ok {
			res.Errors = append(res.Errors, DecompositionError{
				Code:    "unowned_integration",
				Message: fmt.Sprintf("integration requirement %q references unknown owner slice %q", req, owner),
			})
		}
	}

	// Conditional independent decomposition review check.
	sa := ResolveScopeAssessment(parent)
	needsReview, reason := requiresIndependentDecompositionReview(parent, meta, sa, plan)
	res.RequiresIndependentReview = needsReview
	res.IndependentReviewReason = reason

	res.Valid = len(res.Errors) == 0
	return res
}

func requiresIndependentDecompositionReview(parent Issue, meta *CapabilityMeta, sa *ScopeAssessment, plan DecompositionPlan) (bool, string) {
	if plan.RequiresIndependentReview || (meta != nil && meta.RequiresDecompositionReview) {
		return true, "explicitly flagged for independent decomposition review"
	}
	if sa != nil {
		if strings.EqualFold(strings.TrimSpace(sa.FinancialRisk), "high") {
			return true, "high financial correctness risk"
		}
		if len(sa.AffectedDomains) >= 4 || (sa.MultipleEngines && sa.JurisdictionRules) {
			return true, "architecturally complex multi-domain/jurisdiction capability"
		}
	}
	if len(plan.Slices) >= 8 {
		return true, fmt.Sprintf("large decomposition graph (%d slices)", len(plan.Slices))
	}
	return false, ""
}

func topologicalSortSlices(slices []PlannedSlice, validKeys map[string]PlannedSlice) ([]string, []string) {
	inDegree := make(map[string]int, len(validKeys))
	dependents := make(map[string][]string, len(validKeys))
	for k := range validKeys {
		inDegree[k] = 0
	}
	for _, s := range slices {
		k := strings.TrimSpace(s.Key)
		if _, ok := validKeys[k]; !ok {
			continue
		}
		seenDep := map[string]bool{}
		for _, dep := range s.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == k || seenDep[dep] {
				continue
			}
			if _, ok := validKeys[dep]; ok {
				seenDep[dep] = true
				dependents[dep] = append(dependents[dep], k)
				inDegree[k]++
			}
		}
	}

	var queue []string
	for k, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, k)
		}
	}
	sort.Strings(queue)

	var order []string
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		order = append(order, curr)
		deps := dependents[curr]
		sort.Strings(deps)
		for _, next := range deps {
			inDegree[next]--
			if inDegree[next] == 0 {
				queue = append(queue, next)
				sort.Strings(queue)
			}
		}
	}

	if len(order) < len(validKeys) {
		var cyclic []string
		for k, deg := range inDegree {
			if deg > 0 {
				cyclic = append(cyclic, k)
			}
		}
		return nil, cyclic
	}
	return order, nil
}

// CanonicalSliceKey builds the deterministic idempotency key for a child slice.
func CanonicalSliceKey(parentNumber int, sliceKey string) string {
	k := strings.TrimSpace(sliceKey)
	prefix := fmt.Sprintf("cap-%d:", parentNumber)
	if strings.HasPrefix(k, prefix) {
		return k
	}
	return prefix + k
}

// PlanChildMaterialization computes the idempotent set of child GitHub issues
// to create for a validated DecompositionPlan. Retries, restarts, and webhook
// replays will never schedule duplicate creation for already-materialized slices.
func PlanChildMaterialization(parent Issue, plan DecompositionPlan, existingIssues []Issue) (MaterializationPlan, error) {
	return PlanChildMaterializationWithOptions(parent, plan, existingIssues, ArchApprovalOptions{})
}

// PlanChildMaterializationWithOptions computes the idempotent child materialization
// plan with explicit architecture-approval options. Already-started partial
// materializations are grandfathered so retries/restarts stay idempotent.
func PlanChildMaterializationWithOptions(parent Issue, plan DecompositionPlan, existingIssues []Issue, opts ArchApprovalOptions) (MaterializationPlan, error) {
	if !opts.HasMaterializedChildren {
		opts.HasMaterializedChildren = hasExistingChildrenForParent(parent.Number, existingIssues)
	}
	val := ValidateDecompositionWithOptions(parent, plan, opts)
	if !val.Valid {
		return MaterializationPlan{}, fmt.Errorf("cannot materialize invalid decomposition plan for #%d (%d error(s))", parent.Number, len(val.Errors))
	}

	existingByKey := make(map[string]int)
	for _, iss := range existingIssues {
		if sm := ResolveSliceMeta(iss); sm != nil && sm.SliceKey != "" {
			existingByKey[sm.SliceKey] = iss.Number
			if sm.ParentCapability == parent.Number {
				existingByKey[CanonicalSliceKey(parent.Number, sm.SliceKey)] = iss.Number
			}
		}
	}

	sliceMap := make(map[string]PlannedSlice, len(plan.Slices))
	for _, s := range plan.Slices {
		sliceMap[strings.TrimSpace(s.Key)] = s
	}

	out := MaterializationPlan{
		CapabilityIssue: parent.Number,
		AlreadyExists:   make(map[string]int),
	}

	bucket := mixBucket(parent.Labels)
	if bucket == "" {
		bucket = "feature"
	}

	for _, key := range val.TopologicalOrder {
		s := sliceMap[key]
		canonKey := CanonicalSliceKey(parent.Number, key)
		if existingNum, ok := existingByKey[canonKey]; ok {
			out.AlreadyExists[canonKey] = existingNum
			continue
		}
		if existingNum, ok := existingByKey[key]; ok {
			out.AlreadyExists[canonKey] = existingNum
			continue
		}

		depKeys := make([]string, 0, len(s.DependsOn))
		for _, d := range s.DependsOn {
			depKeys = append(depKeys, CanonicalSliceKey(parent.Number, d))
		}
		sort.Strings(depKeys)

		meta := SliceMeta{
			ParentCapability:  parent.Number,
			SliceKey:          canonKey,
			DependsOnKeys:     depKeys,
			SatisfiesCriteria: s.SatisfiesCriteria,
			Complexity:        s.Complexity,
		}
		metaJSON, _ := json.Marshal(meta)

		var body strings.Builder
		fmt.Fprintf(&body, "Parent capability: #%d\n", parent.Number)
		fmt.Fprintf(&body, "<!-- planfi-slice-key: %s -->\n", canonKey)
		fmt.Fprintf(&body, "<!-- planfi-slice-meta: %s -->\n\n", string(metaJSON))
		fmt.Fprintf(&body, "## Outcome\n%s\n\n", strings.TrimSpace(s.Outcome))
		fmt.Fprintf(&body, "## Scope\n%s\n\n", strings.TrimSpace(s.Scope))
		if len(s.AcceptanceCriteria) > 0 {
			body.WriteString("## Acceptance Criteria\n")
			for _, ac := range s.AcceptanceCriteria {
				fmt.Fprintf(&body, "- %s\n", ac)
			}
			body.WriteByte('\n')
		}
		if len(s.RequiredTests) > 0 {
			body.WriteString("## Required Tests\n")
			for _, tc := range s.RequiredTests {
				fmt.Fprintf(&body, "- %s\n", tc)
			}
			body.WriteByte('\n')
		}
		if len(s.SharedContracts) > 0 {
			body.WriteString("## Shared Contracts\n")
			for _, c := range s.SharedContracts {
				fmt.Fprintf(&body, "- %s\n", c)
			}
			body.WriteByte('\n')
		}
		if len(s.OutOfScope) > 0 {
			body.WriteString("## Out of Scope\n")
			for _, o := range s.OutOfScope {
				fmt.Fprintf(&body, "- %s\n", o)
			}
			body.WriteByte('\n')
		}

		out.ToCreate = append(out.ToCreate, ChildIssueSpec{
			SliceKey:         canonKey,
			ParentCapability: parent.Number,
			Title:            strings.TrimSpace(s.Title),
			Body:             strings.TrimSpace(body.String()) + "\n",
			Labels:           []string{LabelTypeSlice, "stage:ready", "mix:" + bucket},
			DependsOnKeys:    depKeys,
		})
	}

	if len(out.AlreadyExists) == 0 {
		out.AlreadyExists = nil
	}
	return out, nil
}

func normalizeTextKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}
