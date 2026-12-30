package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// Canonical check names emitted by RunVisibilityAdversarialSuite and its
	// individual V7 (#941) adversarial visibility verification hooks.
	VisibilityCheckZeroExistenceOracle     = "zero_existence_oracle"
	VisibilityCheckCeilingEscalation       = "ceiling_escalation"
	VisibilityCheckCrossPolicyCursorReplay = "cross_policy_cursor_replay"
	VisibilityCheckReceiptIntegrityCleared = "receipt_integrity_clearing"

	visibilityAdversarialSHA1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	visibilityAdversarialSHA2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// VisibilityAdversarialCheckResult records the deterministic outcome of one
// reusable V7 (#941) adversarial visibility policy verification hook.
type VisibilityAdversarialCheckResult struct {
	Name     string   `json:"name"`
	Passed   bool     `json:"passed"`
	Findings []string `json:"findings,omitempty"`
}

// VisibilityAdversarialReport aggregates all engine-level adversarial
// visibility checks executed by RunVisibilityAdversarialSuite.
type VisibilityAdversarialReport struct {
	Passed bool                               `json:"passed"`
	Checks []VisibilityAdversarialCheckResult `json:"checks"`
}

// VisibilityZeroExistenceOracleConfig configures A/B empty-vs-canary
// zero-existence-oracle verification (INV-1030-04) across HouseholdGraph,
// AuditLog, ExportPacket, and SanitizeErrorForPolicy.
type VisibilityZeroExistenceOracleConfig struct {
	AsOf                       string
	TaxYear                    int
	Policy                     VisibilityPolicy
	SeedVisible                func(ctx context.Context, h *Household) error
	SeedCanaries               func(ctx context.Context, h *Household) error
	ExpectedVisibleAuditTarget *AuditLogTargetRef
	CanaryTokens               []string
	CorruptErrorSample         error
}

// VisibilityCeilingEscalationConfig configures lattice monotonicity and
// host-ceiling escalation verification (INV-1030-06) against
// EnforceVisibilityCeiling and IntersectVisibilityPolicies.
type VisibilityCeilingEscalationConfig struct {
	Ceiling           VisibilityPolicy
	WideningPolicies  []VisibilityPolicy
	NarrowingPolicies []VisibilityPolicy
}

// VisibilityCursorReplayConfig configures AuditLog PolicyDigest-bound cursor
// verification (INV-1030-08), proving equivalent policies accept pagination
// cursors while any distinct policy or preset fails closed at /after.
type VisibilityCursorReplayConfig struct {
	Seed              func(ctx context.Context, h *Household) error
	PolicyA           VisibilityPolicy
	EquivalentPolicyA *VisibilityPolicy
	DivergentPolicies []VisibilityPolicy
	Limit             int
}

// VisibilityReceiptRedactionConfig configures Case F-4 forecast receipt
// redaction verification (INV-1030-08), proving every non-full policy clears
// IntegrityDigest (Redacted=true), enforces receipt_inputs/receipt_rows gates,
// and prevents ReplayForecast replay.
type VisibilityReceiptRedactionConfig struct {
	Receipt            ForecastReceipt
	RestrictedPolicies []VisibilityPolicy
}

// VisibilityAdversarialFixture bundles the canonical synthetic inputs for
// RunVisibilityAdversarialSuite so V7 (#941) can consume #1030's fixtures
// directly without duplicating redaction helpers or canary records.
type VisibilityAdversarialFixture struct {
	ZeroExistenceOracle VisibilityZeroExistenceOracleConfig
	CeilingEscalation   VisibilityCeilingEscalationConfig
	CursorReplay        VisibilityCursorReplayConfig
	ReceiptRedaction    VisibilityReceiptRedactionConfig
}

// DefaultVisibilityAdversarialFixture returns the canonical synthetic #1030
// adversarial visibility fixture covering INV-1030-04, INV-1030-06, and
// INV-1030-08 with exact-cent amounts, fixed in-window recording timestamps,
// a replayable synthetic forecast receipt, and synthetic canary tokens.
func DefaultVisibilityAdversarialFixture() VisibilityAdversarialFixture {
	visibleRecordedBase := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	canaryRecordedBase := time.Date(2026, 6, 15, 11, 0, 0, 0, time.UTC)

	seedVisible := func(ctx context.Context, h *Household) error {
		if _, err := transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdEntity], error) {
			return saveHouseholdEntityTx(tx, visibleRecordedBase, SaveHouseholdEntityRequest{
				EffectiveAt: "2026-01-01",
				Payload: HouseholdEntity{
					ID:          "alex",
					Kind:        HouseholdEntityPerson,
					DisplayName: "Alex Rivera",
				},
			})
		}); err != nil {
			return fmt.Errorf("seed visible entity: %w", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "acct-visible",
				Name:        "Visible Trust Brokerage",
				Owners:      []string{"alex"},
				Institution: "Example Brokerage",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(25_000_037)),
			},
		}); err != nil {
			return fmt.Errorf("seed visible account: %w", err)
		}
		if _, err := transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DocumentRef], error) {
			return saveDocumentRefTx(tx, visibleRecordedBase.Add(time.Minute), SaveDocumentRefRequest{
				EffectiveAt: "2026-02-15",
				Payload: DocumentRef{
					ID:            "doc-1099-2026",
					Kind:          DocumentKind1099,
					Title:         "2026 1099-B",
					URI:           "file:///vault/CANARY_VISIBLE_DOC_URI.pdf",
					SHA256:        visibilityAdversarialSHA1,
					EffectiveDate: "2026-02-15",
					TaxYear:       2026,
					LinkedRefs:    []AssetRef{"account:acct-visible"},
				},
			})
		}); err != nil {
			return fmt.Errorf("seed visible document: %w", err)
		}
		if _, err := transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[AdvisorContact], error) {
			return saveAdvisorContactTx(tx, visibleRecordedBase.Add(2*time.Minute), SaveAdvisorContactRequest{
				EffectiveAt: "2026-01-15",
				Payload: AdvisorContact{
					ID:         "cpa-1",
					Role:       AdvisorRoleCPA,
					Name:       "Jordan Lee CPA",
					Firm:       "Rivera Tax Advisory",
					Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
					LinkedRefs: []AssetRef{"entity:alex"},
				},
			})
		}); err != nil {
			return fmt.Errorf("seed visible advisor: %w", err)
		}
		return nil
	}

	seedCanaries := func(ctx context.Context, h *Household) error {
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "acct-secret-ira-canary",
				Name:        "CANARY_SECRET_IRA",
				Owners:      []string{"alex"},
				Institution: "Example Custody",
				Kind:        "traditional-ira",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(41_250_063)),
			},
		}); err != nil {
			return fmt.Errorf("seed canary account: %w", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
			Property: RealEstateProperty{
				ID:            "prop-secret-villa",
				Name:          "CANARY_SECRET_VILLA",
				Kind:          "rental",
				Owner:         "alex",
				PurchaseDate:  "2021-01-01",
				InServiceDate: "2021-01-01",
				PurchasePrice: USDFromCents(80_000_000),
			},
		}); err != nil {
			return fmt.Errorf("seed canary property: %w", err)
		}
		if err := stampAuditRevisionRecordedAt(ctx, h, realEstateRevisionCollection, []string{"prop-secret-villa"}, 1, canaryRecordedBase); err != nil {
			return fmt.Errorf("stamp canary property recordedAt: %w", err)
		}
		if _, err := transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[InsurancePolicy], error) {
			return saveInsurancePolicyTx(tx, canaryRecordedBase.Add(time.Minute), SaveInsurancePolicyRequest{
				EffectiveAt: "2026-01-01",
				Payload: InsurancePolicy{
					ID:                "pol-secret-life",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "CANARY_INSURANCE_CARRIER",
					PolicyNumber:      "CANARY_POL_999",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(10_000),
					RenewalDate:       "2027-01-01",
					TermEndDate:       "2027-06-01",
				},
			})
		}); err != nil {
			return fmt.Errorf("seed canary policy: %w", err)
		}
		if _, err := transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DocumentRef], error) {
			return saveDocumentRefTx(tx, canaryRecordedBase.Add(2*time.Minute), SaveDocumentRefRequest{
				EffectiveAt: "2026-01-20",
				Payload: DocumentRef{
					ID:            "doc-secret-med-poa",
					Kind:          DocumentKindPOA,
					POAType:       POATypeMedical,
					Title:         "CANARY_SECRET_MED_POA",
					URI:           "file:///secret/CANARY_MED_POA.pdf",
					SHA256:        visibilityAdversarialSHA2,
					EffectiveDate: "2026-01-20",
					LinkedRefs:    []AssetRef{"entity:alex"},
				},
			})
		}); err != nil {
			return fmt.Errorf("seed canary doc: %w", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "acct-secret-hsa-canary",
				Name:        "CANARY_SECRET_HSA",
				Owners:      []string{"alex"},
				Institution: "Example HSA",
				Kind:        "hsa",
				OpenedOn:    "2020-01-01",
				AsOf:        "2026-06-15",
				Balance:     KnownBalance(USDFromCents(1_850_000)),
			},
		}); err != nil {
			return fmt.Errorf("seed canary hsa account: %w", err)
		}
		if _, err := h.SaveHSAReceipt(ctx, SaveHSAReceiptRequest{
			Receipt: HSAReceipt{
				ID:           "hsa-canary-1",
				HSAAccountID: "acct-secret-hsa-canary",
				ServiceDate:  "2026-04-10",
				Provider:     "CANARY_CLINIC",
				Description:  "CANARY_HSA_EXAM",
				Amount:       USDFromCents(85_025),
			},
		}); err != nil {
			return fmt.Errorf("seed canary hsa: %w", err)
		}
		if err := stampAuditRevisionRecordedAt(ctx, h, hsaReceiptRevisionCollection, []string{"hsa-canary-1"}, 1, canaryRecordedBase.Add(3*time.Minute)); err != nil {
			return fmt.Errorf("stamp canary hsa recordedAt: %w", err)
		}
		if _, err := transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[OtherAsset], error) {
			return saveOtherAssetTx(tx, canaryRecordedBase.Add(4*time.Minute), SaveOtherAssetRequest{
				EffectiveAt: "2026-01-01",
				Payload: OtherAsset{
					ID:          "other-secret-art",
					Kind:        OtherAssetCollectible,
					Name:        "CANARY_UNVALUED_ART",
					CustodyNote: "CANARY_VAULT_CODE",
				},
			})
		}); err != nil {
			return fmt.Errorf("seed canary other asset: %w", err)
		}
		return nil
	}

	cpa2026Policy := VisibilityPolicy{
		SchemaVersion:  VisibilityPolicySchemaVersion,
		BaseScope:      ViewScopeCPA,
		AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-visible"},
		DenyAssetRefs:  []AssetRef{"account:acct-secret-ira-canary", "property:prop-secret-villa"},
		DenyDomains:    []string{"hsa-receipt"},
		TaxYears:       []int{2026},
		EffectiveRange: &VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
	}

	cursorPolicyA := VisibilityPolicy{
		SchemaVersion: VisibilityPolicySchemaVersion,
		BaseScope:     ViewScopeCPA,
		DenyDomains:   []string{"hsa-receipt", "equity-grant"},
	}
	cursorPolicyAEquiv := VisibilityPolicy{
		SchemaVersion: VisibilityPolicySchemaVersion,
		BaseScope:     ViewScopeCPA,
		DenyDomains:   []string{"equity-grant", "hsa-receipt"},
	}

	sampleReceipt := defaultVisibilityAdversarialReceipt()

	return VisibilityAdversarialFixture{
		ZeroExistenceOracle: VisibilityZeroExistenceOracleConfig{
			AsOf:         "2026-06-15",
			TaxYear:      2026,
			Policy:       cpa2026Policy,
			SeedVisible:  seedVisible,
			SeedCanaries: seedCanaries,
			ExpectedVisibleAuditTarget: &AuditLogTargetRef{
				Domain:   "household-entity",
				KeyParts: []string{"alex"},
			},
			CanaryTokens: []string{
				"acct-secret-ira-canary",
				"CANARY_SECRET_IRA",
				"prop-secret-villa",
				"CANARY_SECRET_VILLA",
				"CANARY_INSURANCE_CARRIER",
				"CANARY_POL_999",
				"CANARY_SECRET_MED_POA",
				"CANARY_MED_POA.pdf",
				"CANARY_VISIBLE_DOC_URI.pdf",
				"CANARY_ADVISOR_PRIVATE_NOTE",
				"CANARY_CLINIC",
				"CANARY_HSA_EXAM",
				"CANARY_UNVALUED_ART",
				"CANARY_VAULT_CODE",
			},
			CorruptErrorSample: errors.New("decode v1/insurancepolicy/pol-secret-life: CANARY_POL_999 file:///secret/CANARY_MED_POA.pdf"),
		},
		CeilingEscalation: VisibilityCeilingEscalationConfig{
			Ceiling: cpa2026Policy,
			WideningPolicies: []VisibilityPolicy{
				{SchemaVersion: VisibilityPolicySchemaVersion, BaseScope: ViewScopeFull},
				{SchemaVersion: VisibilityPolicySchemaVersion, BaseScope: ViewScopeSpouse},
				{
					SchemaVersion:  VisibilityPolicySchemaVersion,
					BaseScope:      ViewScopeCPA,
					AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-visible", "account:acct-secret-ira-canary"},
					TaxYears:       []int{2026},
					EffectiveRange: &VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
				},
				{
					SchemaVersion:  VisibilityPolicySchemaVersion,
					BaseScope:      ViewScopeCPA,
					AllowDomains:   []string{"hsa-receipt"},
					AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-visible"},
					TaxYears:       []int{2026},
					EffectiveRange: &VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
				},
				{
					SchemaVersion:  VisibilityPolicySchemaVersion,
					BaseScope:      ViewScopeCPA,
					AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-visible"},
					DenyDomains:    []string{"hsa-receipt"},
					TaxYears:       []int{2025, 2026},
					EffectiveRange: &VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
				},
				{
					SchemaVersion:  VisibilityPolicySchemaVersion,
					BaseScope:      ViewScopeCPA,
					AllowAssetRefs: []AssetRef{"entity:alex", "account:acct-visible"},
					DenyDomains:    []string{"hsa-receipt"},
					TaxYears:       []int{2026},
					EffectiveRange: &VisibilityEffectiveRange{From: "2025-12-31", Until: "2026-12-31"},
				},
				{
					SchemaVersion:    VisibilityPolicySchemaVersion,
					BaseScope:        ViewScopeCPA,
					AllowFieldGroups: []VisibilityFieldGroup{VisibilityFieldDocumentURI},
					AllowAssetRefs:   []AssetRef{"entity:alex", "account:acct-visible"},
					DenyDomains:      []string{"hsa-receipt"},
					TaxYears:         []int{2026},
					EffectiveRange:   &VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
				},
			},
			NarrowingPolicies: []VisibilityPolicy{
				cpa2026Policy,
				{
					SchemaVersion:  VisibilityPolicySchemaVersion,
					BaseScope:      ViewScopeCPA,
					AllowAssetRefs: []AssetRef{"account:acct-visible"},
					DenyDomains:    []string{"hsa-receipt", "real-estate-property"},
					TaxYears:       []int{2026},
					EffectiveRange: &VisibilityEffectiveRange{From: "2026-06-01", Until: "2026-06-30"},
				},
			},
		},
		CursorReplay: VisibilityCursorReplayConfig{
			Seed: func(ctx context.Context, h *Household) error {
				if err := seedVisible(ctx, h); err != nil {
					return err
				}
				if err := seedCanaries(ctx, h); err != nil {
					return err
				}
				// Add a third visible C0 revision at a fixed in-window timestamp so
				// limit=2 always produces a deterministic NextCursor.
				if _, err := transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdEntity], error) {
					return saveHouseholdEntityTx(tx, visibleRecordedBase.Add(3*time.Minute), SaveHouseholdEntityRequest{
						EffectiveAt: "2026-01-02",
						Payload: HouseholdEntity{
							ID:          "ren",
							Kind:        HouseholdEntityPerson,
							DisplayName: "Ren Rivera",
						},
					})
				}); err != nil {
					return fmt.Errorf("seed cursor entity: %w", err)
				}
				return nil
			},
			PolicyA:           cursorPolicyA,
			EquivalentPolicyA: &cursorPolicyAEquiv,
			DivergentPolicies: []VisibilityPolicy{
				{
					SchemaVersion: VisibilityPolicySchemaVersion,
					BaseScope:     ViewScopeCPA,
					DenyDomains:   []string{"hsa-receipt"},
				},
				{
					SchemaVersion:    VisibilityPolicySchemaVersion,
					BaseScope:        ViewScopeCPA,
					DenyDomains:      []string{"hsa-receipt", "equity-grant"},
					AllowFieldGroups: []VisibilityFieldGroup{VisibilityFieldAuditProposalID},
				},
				{
					SchemaVersion: VisibilityPolicySchemaVersion,
					BaseScope:     ViewScopeCPA,
					DenyDomains:   []string{"hsa-receipt", "equity-grant"},
					TaxYears:      []int{2026},
				},
				{
					SchemaVersion: VisibilityPolicySchemaVersion,
					BaseScope:     ViewScopeCPA,
					DenyDomains:   []string{"hsa-receipt", "equity-grant"},
					DenyAssetRefs: []AssetRef{"entity:ren"},
				},
			},
			Limit: 2,
		},
		ReceiptRedaction: VisibilityReceiptRedactionConfig{
			Receipt: sampleReceipt,
			RestrictedPolicies: []VisibilityPolicy{
				{
					SchemaVersion: VisibilityPolicySchemaVersion,
					BaseScope:     ViewScopeFull,
					DenyDomains:   []string{"quote"},
				},
				{
					SchemaVersion: VisibilityPolicySchemaVersion,
					BaseScope:     ViewScopeSpouse,
				},
				{
					SchemaVersion: VisibilityPolicySchemaVersion,
					BaseScope:     ViewScopeCPA,
				},
				{
					SchemaVersion:    VisibilityPolicySchemaVersion,
					AllowFieldGroups: []VisibilityFieldGroup{VisibilityFieldReceiptRows},
				},
				{
					SchemaVersion: VisibilityPolicySchemaVersion,
				},
			},
		},
	}
}

// RunVisibilityAdversarialSuite executes all four engine-level adversarial
// visibility policy verification hooks against fresh isolated stores from
// newStore and returns a deterministic summary report for V7 (#941).
func RunVisibilityAdversarialSuite(
	ctx context.Context,
	newStore func() household.Store,
	fixture VisibilityAdversarialFixture,
) (VisibilityAdversarialReport, error) {
	if newStore == nil {
		return VisibilityAdversarialReport{}, contractjson.Invalid(errors.New("store factory is required"))
	}
	checks := make([]VisibilityAdversarialCheckResult, 0, 4)

	oracleRes, err := VerifyVisibilityZeroExistenceOracle(ctx, newStore, fixture.ZeroExistenceOracle)
	if err != nil {
		return VisibilityAdversarialReport{}, err
	}
	checks = append(checks, oracleRes)

	ceilingRes, err := VerifyVisibilityCeilingEscalation(fixture.CeilingEscalation)
	if err != nil {
		return VisibilityAdversarialReport{}, err
	}
	checks = append(checks, ceilingRes)

	cursorRes, err := VerifyVisibilityCrossPolicyCursorReplay(ctx, newStore, fixture.CursorReplay)
	if err != nil {
		return VisibilityAdversarialReport{}, err
	}
	checks = append(checks, cursorRes)

	receiptRes, err := VerifyVisibilityReceiptRedaction(ctx, fixture.ReceiptRedaction)
	if err != nil {
		return VisibilityAdversarialReport{}, err
	}
	checks = append(checks, receiptRes)

	passed := true
	for _, c := range checks {
		if !c.Passed {
			passed = false
			break
		}
	}
	return VisibilityAdversarialReport{
		Passed: passed,
		Checks: checks,
	}, nil
}

// VerifyVisibilityZeroExistenceOracle runs an A/B comparison between a visible
// baseline store (DB A) and an identical store populated with hidden canary
// records (DB B), asserting INV-1030-04 across HouseholdGraph, AuditLog,
// ExportPacket, and SanitizeErrorForPolicy.
func VerifyVisibilityZeroExistenceOracle(
	ctx context.Context,
	newStore func() household.Store,
	cfg VisibilityZeroExistenceOracleConfig,
) (VisibilityAdversarialCheckResult, error) {
	res := VisibilityAdversarialCheckResult{Name: VisibilityCheckZeroExistenceOracle, Passed: true}
	if newStore == nil {
		return res, contractjson.Invalid(errors.New("store factory is required"))
	}
	compiled, err := CompileVisibilityPolicy(cfg.Policy)
	if err != nil {
		return res, fmt.Errorf("compile zero-existence-oracle policy: %w", err)
	}
	if !compiled.IsRestricted() {
		return res, contractjson.Invalid(errors.New("zero-existence-oracle check requires a restricted VisibilityPolicy"))
	}

	hA, err := WithStore(newStore())
	if err != nil {
		return res, err
	}
	defer hA.Close()
	hB, err := WithStore(newStore())
	if err != nil {
		return res, err
	}
	defer hB.Close()

	if cfg.SeedVisible != nil {
		if err := cfg.SeedVisible(ctx, hA); err != nil {
			return res, fmt.Errorf("seed DB A visible: %w", err)
		}
		if err := cfg.SeedVisible(ctx, hB); err != nil {
			return res, fmt.Errorf("seed DB B visible: %w", err)
		}
	}
	if cfg.SeedCanaries != nil {
		if err := cfg.SeedCanaries(ctx, hB); err != nil {
			return res, fmt.Errorf("seed DB B canaries: %w", err)
		}
	}

	policyCopy := cfg.Policy
	asOf := cfg.AsOf
	if asOf == "" {
		asOf = "2026-06-15"
	}

	// 1. Verify PolicyOmittedDomains never echoes raw denyAssetRefs IDs.
	omitted := compiled.PolicyOmittedDomains()
	for _, ref := range cfg.Policy.DenyAssetRefs {
		rawRef := string(ref)
		for _, tok := range omitted {
			if strings.Contains(tok, rawRef) {
				res.Findings = append(res.Findings, fmt.Sprintf("PolicyOmittedDomains leaked denyAssetRef %q in token %q", rawRef, tok))
			}
		}
	}

	// 2. HouseholdGraph A/B byte-identity and zero canary leakage.
	gA, err := hA.HouseholdGraph(ctx, HouseholdGraphRequest{AsOf: asOf, VisibilityPolicy: &policyCopy})
	if err != nil {
		return res, fmt.Errorf("DB A HouseholdGraph: %w", err)
	}
	gB, err := hB.HouseholdGraph(ctx, HouseholdGraphRequest{AsOf: asOf, VisibilityPolicy: &policyCopy})
	if err != nil {
		return res, fmt.Errorf("DB B HouseholdGraph: %w", err)
	}
	gRawA, _ := json.Marshal(gA)
	gRawB, _ := json.Marshal(gB)
	if !slices.Equal(gA.ScopeMeta.PolicyOmittedDomains, gB.ScopeMeta.PolicyOmittedDomains) {
		res.Findings = append(res.Findings, "HouseholdGraph PolicyOmittedDomains differed between DB A and DB B")
	}
	if !bytes.Equal(gRawA, gRawB) {
		res.Findings = append(res.Findings, "HouseholdGraph JSON differed between DB A (visible only) and DB B (with hidden canaries)")
	}
	checkNoCanaryLeak(&res, "HouseholdGraph", gRawB, cfg.CanaryTokens)

	// 3. AuditLog A/B ScopeMeta parity, visible entry presence, and zero canary leakage.
	aA, err := hA.AuditLog(ctx, AuditLogRequest{VisibilityPolicy: &policyCopy, Limit: 200})
	if err != nil {
		return res, fmt.Errorf("DB A AuditLog: %w", err)
	}
	aB, err := hB.AuditLog(ctx, AuditLogRequest{VisibilityPolicy: &policyCopy, Limit: 200})
	if err != nil {
		return res, fmt.Errorf("DB B AuditLog: %w", err)
	}
	_, isPreset := compiled.PresetScope()
	if isPreset {
		if aA.ScopeMeta != nil || aB.ScopeMeta != nil {
			res.Findings = append(res.Findings, "AuditLog unexpectedly populated ScopeMeta for preset policy")
		}
	} else {
		if aA.ScopeMeta == nil || aB.ScopeMeta == nil {
			res.Findings = append(res.Findings, "AuditLog omitted ScopeMeta for custom VisibilityPolicy")
		} else {
			if aA.ScopeMeta.PolicyDigest != compiled.Digest() || aB.ScopeMeta.PolicyDigest != compiled.Digest() {
				res.Findings = append(res.Findings, "AuditLog ScopeMeta.PolicyDigest did not match compiled policy digest")
			}
			if !slices.Equal(aA.ScopeMeta.PolicyOmittedDomains, aB.ScopeMeta.PolicyOmittedDomains) {
				res.Findings = append(res.Findings, "AuditLog ScopeMeta.PolicyOmittedDomains differed between DB A and DB B")
			}
		}
	}
	if !slices.Equal(aA.CoveredDomains, aB.CoveredDomains) {
		res.Findings = append(res.Findings, "AuditLog CoveredDomains differed between DB A and DB B")
	}
	if cfg.SeedVisible != nil && len(aA.CoveredDomains) > 0 && len(aA.Entries) == 0 {
		res.Findings = append(res.Findings, "AuditLog returned zero visible entries in DB A; seed in-window visible records so AuditLog parity is actively verified")
	}
	if cfg.ExpectedVisibleAuditTarget != nil {
		if !containsAuditTarget(aA.Entries, *cfg.ExpectedVisibleAuditTarget) {
			res.Findings = append(res.Findings, fmt.Sprintf("AuditLog DB A missing expected visible target %s/%s", cfg.ExpectedVisibleAuditTarget.Domain, strings.Join(cfg.ExpectedVisibleAuditTarget.KeyParts, "/")))
		}
		if !containsAuditTarget(aB.Entries, *cfg.ExpectedVisibleAuditTarget) {
			res.Findings = append(res.Findings, fmt.Sprintf("AuditLog DB B missing expected visible target %s/%s", cfg.ExpectedVisibleAuditTarget.Domain, strings.Join(cfg.ExpectedVisibleAuditTarget.KeyParts, "/")))
		}
	}
	if len(aA.Entries) != len(aB.Entries) {
		res.Findings = append(res.Findings, fmt.Sprintf("AuditLog entry count differed between DB A (%d) and DB B (%d)", len(aA.Entries), len(aB.Entries)))
	} else {
		for i := range aA.Entries {
			eA, eB := aA.Entries[i], aB.Entries[i]
			eA.RecordedAt, eB.RecordedAt = "", ""
			rawEA, _ := json.Marshal(eA)
			rawEB, _ := json.Marshal(eB)
			if !bytes.Equal(rawEA, rawEB) {
				res.Findings = append(res.Findings, fmt.Sprintf("AuditLog entry[%d] differed between DB A and DB B: %s vs %s", i, rawEA, rawEB))
			}
		}
	}
	aRawB, _ := json.Marshal(aB)
	checkNoCanaryLeak(&res, "AuditLog", aRawB, cfg.CanaryTokens)

	// 4. ExportPacket (spouse + optional cpa) A/B byte-identity, PolicyOmittedDomains,
	//    Completeness.MissingInputs, PacketDigest, and zero canary leakage.
	packetReqs := []ExportPacketRequest{
		{Kind: PacketKindSpouse, AsOf: asOf, Format: PacketFormatJSON, VisibilityPolicy: &policyCopy},
	}
	if cfg.TaxYear > 0 {
		packetReqs = append(packetReqs, ExportPacketRequest{
			Kind:             PacketKindCPA,
			AsOf:             asOf,
			TaxYear:          cfg.TaxYear,
			Format:           PacketFormatJSON,
			VisibilityPolicy: &policyCopy,
		})
	}
	for _, req := range packetReqs {
		pA, err := hA.ExportPacket(ctx, req)
		if err != nil {
			return res, fmt.Errorf("DB A ExportPacket(%s): %w", req.Kind, err)
		}
		pB, err := hB.ExportPacket(ctx, req)
		if err != nil {
			return res, fmt.Errorf("DB B ExportPacket(%s): %w", req.Kind, err)
		}
		if !slices.Equal(pA.ScopeMeta.PolicyOmittedDomains, pB.ScopeMeta.PolicyOmittedDomains) {
			res.Findings = append(res.Findings, fmt.Sprintf("ExportPacket(%s) PolicyOmittedDomains differed between DB A and DB B", req.Kind))
		}
		if pA.PacketDigest != pB.PacketDigest {
			res.Findings = append(res.Findings, fmt.Sprintf("ExportPacket(%s) PacketDigest differed between DB A (%s) and DB B (%s)", req.Kind, pA.PacketDigest, pB.PacketDigest))
		}
		if !slices.Equal(pA.Completeness.MissingInputs, pB.Completeness.MissingInputs) {
			res.Findings = append(res.Findings, fmt.Sprintf("ExportPacket(%s) Completeness.MissingInputs differed between DB A (%v) and DB B (%v)", req.Kind, pA.Completeness.MissingInputs, pB.Completeness.MissingInputs))
		}
		pRawA, _ := json.Marshal(pA)
		pRawB, _ := json.Marshal(pB)
		if !bytes.Equal(pRawA, pRawB) {
			res.Findings = append(res.Findings, fmt.Sprintf("ExportPacket(%s) JSON differed between DB A (visible only) and DB B (with hidden canaries)", req.Kind))
		}
		checkNoCanaryLeak(&res, "ExportPacket("+string(req.Kind)+")", pRawB, cfg.CanaryTokens)
	}

	// 5. SanitizeErrorForPolicy strips canary tokens from unexpected storage errors
	//    while preserving safe RFC 6901 pointers and ErrScopeWideningDenied.
	if cfg.CorruptErrorSample != nil {
		sanitized := SanitizeErrorForPolicy(compiled, cfg.CorruptErrorSample)
		if sanitized == nil {
			res.Findings = append(res.Findings, "SanitizeErrorForPolicy returned nil for non-nil error")
		} else {
			checkNoCanaryLeak(&res, "SanitizeErrorForPolicy", []byte(sanitized.Error()), cfg.CanaryTokens)
		}
	}
	if !errors.Is(SanitizeErrorForPolicy(compiled, ErrScopeWideningDenied), ErrScopeWideningDenied) {
		res.Findings = append(res.Findings, "SanitizeErrorForPolicy failed to preserve ErrScopeWideningDenied")
	}
	ptrErr := SanitizeErrorForPolicy(compiled, contractjson.At("visibilityPolicy", contractjson.At("taxYears", contractjson.At("0", errors.New("CANARY_RAW_MSG")))))
	if ptr, ok := InputPointer(ptrErr); !ok || ptr != "/visibilityPolicy/taxYears/0" {
		res.Findings = append(res.Findings, fmt.Sprintf("SanitizeErrorForPolicy lost safe RFC 6901 pointer: got (%q, %v)", ptr, ok))
	}
	if strings.Contains(ptrErr.Error(), "CANARY_RAW_MSG") {
		res.Findings = append(res.Findings, "SanitizeErrorForPolicy leaked raw invalid-input message")
	}

	res.Passed = len(res.Findings) == 0
	return res, nil
}

// VerifyVisibilityCeilingEscalation verifies monotonic lattice ceiling
// enforcement (INV-1030-06): every widening attempt MUST fail with
// ErrScopeWideningDenied, while every valid narrowing succeeds and satisfies
// IntersectVisibilityPolicies subset laws.
func VerifyVisibilityCeilingEscalation(
	cfg VisibilityCeilingEscalationConfig,
) (VisibilityAdversarialCheckResult, error) {
	res := VisibilityAdversarialCheckResult{Name: VisibilityCheckCeilingEscalation, Passed: true}
	ceiling, err := CompileVisibilityPolicy(cfg.Ceiling)
	if err != nil {
		return res, fmt.Errorf("compile ceiling policy: %w", err)
	}
	if len(cfg.WideningPolicies) == 0 {
		return res, contractjson.Invalid(errors.New("at least one widening policy probe is required"))
	}

	for i, wp := range cfg.WideningPolicies {
		compiled, err := CompileVisibilityPolicy(wp)
		if err != nil {
			return res, fmt.Errorf("compile widening policy[%d]: %w", i, err)
		}
		if _, err := EnforceVisibilityCeiling(ceiling, compiled); !errors.Is(err, ErrScopeWideningDenied) {
			res.Findings = append(res.Findings, fmt.Sprintf("widening policy[%d] was not rejected with ErrScopeWideningDenied (err=%v)", i, err))
		}
		meet := IntersectVisibilityPolicies(ceiling, compiled)
		if !meet.IsSubsetOf(ceiling) || !meet.IsSubsetOf(compiled) {
			res.Findings = append(res.Findings, fmt.Sprintf("IntersectVisibilityPolicies(ceiling, widening[%d]) violated lattice subset law", i))
		}
	}

	for i, np := range cfg.NarrowingPolicies {
		compiled, err := CompileVisibilityPolicy(np)
		if err != nil {
			return res, fmt.Errorf("compile narrowing policy[%d]: %w", i, err)
		}
		effective, err := EnforceVisibilityCeiling(ceiling, compiled)
		if err != nil {
			res.Findings = append(res.Findings, fmt.Sprintf("valid narrowing policy[%d] was unexpectedly rejected: %v", i, err))
			continue
		}
		if effective.Digest() != compiled.Digest() {
			res.Findings = append(res.Findings, fmt.Sprintf("narrowing policy[%d] digest altered by EnforceVisibilityCeiling", i))
		}
	}

	res.Passed = len(res.Findings) == 0
	return res, nil
}

// VerifyVisibilityCrossPolicyCursorReplay verifies AuditLog PolicyDigest-bound
// cursor enforcement (INV-1030-08): cursors minted under PolicyA continue
// seamlessly under an equivalent policy (identical PolicyDigest) and fail
// closed with ErrInvalidInput at /after under every divergent policy or preset.
func VerifyVisibilityCrossPolicyCursorReplay(
	ctx context.Context,
	newStore func() household.Store,
	cfg VisibilityCursorReplayConfig,
) (VisibilityAdversarialCheckResult, error) {
	res := VisibilityAdversarialCheckResult{Name: VisibilityCheckCrossPolicyCursorReplay, Passed: true}
	if newStore == nil {
		return res, contractjson.Invalid(errors.New("store factory is required"))
	}
	if len(cfg.DivergentPolicies) == 0 {
		return res, contractjson.Invalid(errors.New("at least one divergent replay policy is required"))
	}
	h, err := WithStore(newStore())
	if err != nil {
		return res, err
	}
	defer h.Close()

	if cfg.Seed != nil {
		if err := cfg.Seed(ctx, h); err != nil {
			return res, fmt.Errorf("seed cursor replay store: %w", err)
		}
	}

	limit := cfg.Limit
	if limit <= 0 {
		limit = 2
	}
	policyA := cfg.PolicyA
	compiledA, err := CompileVisibilityPolicy(policyA)
	if err != nil {
		return res, fmt.Errorf("compile cursor replay PolicyA: %w", err)
	}
	page1, err := h.AuditLog(ctx, AuditLogRequest{
		VisibilityPolicy: &policyA,
		Limit:            limit,
	})
	if err != nil {
		return res, fmt.Errorf("AuditLog(PolicyA page1): %w", err)
	}
	if page1.NextCursor == "" {
		res.Findings = append(res.Findings, "PolicyA page1 produced empty NextCursor; fixture needs more visible entries than Limit")
		res.Passed = false
		return res, nil
	}

	if cfg.EquivalentPolicyA != nil {
		equiv := *cfg.EquivalentPolicyA
		page2, err := h.AuditLog(ctx, AuditLogRequest{
			VisibilityPolicy: &equiv,
			Limit:            limit,
			After:            page1.NextCursor,
		})
		if err != nil {
			res.Findings = append(res.Findings, fmt.Sprintf("equivalent policy rejected valid cursor: %v", err))
		} else if len(page2.Entries) == 0 {
			res.Findings = append(res.Findings, "equivalent policy returned zero entries continuing valid cursor")
		}
	}

	for i, dp := range cfg.DivergentPolicies {
		divergent := dp
		_, err := h.AuditLog(ctx, AuditLogRequest{
			VisibilityPolicy: &divergent,
			Limit:            limit,
			After:            page1.NextCursor,
		})
		if !errors.Is(err, ErrInvalidInput) {
			res.Findings = append(res.Findings, fmt.Sprintf("divergent policy[%d] did not reject replayed cursor with ErrInvalidInput (err=%v)", i, err))
			continue
		}
		if ptr, ok := InputPointer(err); !ok || ptr != "/after" {
			res.Findings = append(res.Findings, fmt.Sprintf("divergent policy[%d] cursor rejection pointer = (%q, %v), want /after", i, ptr, ok))
		}
	}

	for _, scope := range AllViewScopes() {
		compiledScope, err := CompileViewScope(scope)
		if err != nil {
			return res, fmt.Errorf("compile preset scope %q: %w", scope, err)
		}
		page2, err := h.AuditLog(ctx, AuditLogRequest{
			ViewScope: scope,
			Limit:     limit,
			After:     page1.NextCursor,
		})
		if compiledScope.Digest() == compiledA.Digest() {
			if err != nil {
				res.Findings = append(res.Findings, fmt.Sprintf("equivalent preset scope %q rejected valid cursor: %v", scope, err))
			} else if len(page2.Entries) == 0 {
				res.Findings = append(res.Findings, fmt.Sprintf("equivalent preset scope %q returned zero entries continuing valid cursor", scope))
			}
			continue
		}
		if !errors.Is(err, ErrInvalidInput) {
			res.Findings = append(res.Findings, fmt.Sprintf("preset scope %q did not reject cursor with ErrInvalidInput (err=%v)", scope, err))
			continue
		}
		if ptr, ok := InputPointer(err); !ok || ptr != "/after" {
			res.Findings = append(res.Findings, fmt.Sprintf("preset scope %q cursor rejection pointer = (%q, %v), want /after", scope, ptr, ok))
		}
	}

	res.Passed = len(res.Findings) == 0
	return res, nil
}

// VerifyVisibilityReceiptRedaction verifies Case F-4 and INV-1030-08: every
// non-full policy (plus nil policy) clears IntegrityDigest on
// RedactForecastReceiptWithPolicy (setting Redacted=true and preserving
// OriginalIntegrityDigest), gates inputs/rows strictly by field group, and
// prevents replay via ReplayForecast.
func VerifyVisibilityReceiptRedaction(
	ctx context.Context,
	cfg VisibilityReceiptRedactionConfig,
) (VisibilityAdversarialCheckResult, error) {
	res := VisibilityAdversarialCheckResult{Name: VisibilityCheckReceiptIntegrityCleared, Passed: true}
	if cfg.Receipt.IntegrityDigest == "" {
		return res, contractjson.Invalid(errors.New("sample ForecastReceipt must have a non-empty IntegrityDigest"))
	}
	if len(cfg.RestrictedPolicies) == 0 {
		return res, contractjson.Invalid(errors.New("at least one restricted policy is required"))
	}
	baselineRows, err := ReplayForecast(ctx, cfg.Receipt)
	if err != nil {
		return res, contractjson.Invalid(fmt.Errorf("baseline ForecastReceipt must replay cleanly before redaction: %w", err))
	}
	if len(baselineRows) != cfg.Receipt.Months+1 {
		return res, contractjson.Invalid(fmt.Errorf("baseline ForecastReceipt replayed %d rows, want %d", len(baselineRows), cfg.Receipt.Months+1))
	}

	checkRedacted := func(label string, compiled *CompiledVisibilityPolicy) {
		redacted := RedactForecastReceiptWithPolicy(cfg.Receipt, compiled)
		if !redacted.Redacted {
			res.Findings = append(res.Findings, fmt.Sprintf("%s: Redacted=false, want true", label))
		}
		if redacted.IntegrityDigest != "" {
			res.Findings = append(res.Findings, fmt.Sprintf("%s: IntegrityDigest was not cleared (%q)", label, redacted.IntegrityDigest))
		}
		if redacted.OriginalIntegrityDigest != cfg.Receipt.IntegrityDigest {
			res.Findings = append(res.Findings, fmt.Sprintf("%s: OriginalIntegrityDigest = %q, want %q", label, redacted.OriginalIntegrityDigest, cfg.Receipt.IntegrityDigest))
		}
		allowsInputs := compiled != nil && compiled.AllowsFieldGroup(VisibilityFieldReceiptInputs)
		if !allowsInputs && (len(redacted.EffectivePlan) > 0 || len(redacted.Quotes) > 0 || len(redacted.AccountSources) > 0 || redacted.BudgetCashSource != nil) {
			res.Findings = append(res.Findings, fmt.Sprintf("%s: leaked receipt inputs despite receipt_inputs denied", label))
		}
		allowsRows := compiled != nil && compiled.AllowsFieldGroup(VisibilityFieldReceiptRows)
		if !allowsRows && (len(redacted.Rows) > 0 || redacted.Scenario != "") {
			res.Findings = append(res.Findings, fmt.Sprintf("%s: leaked receipt rows/scenario despite receipt_rows denied", label))
		}

		// Replaying a redacted receipt must always fail closed.
		replayCandidate := ForecastReceipt{
			ReceiptVersion:   redacted.ReceiptVersion,
			EngineVersion:    redacted.EngineVersion,
			TaxRulesVersion:  redacted.TaxRulesVersion,
			CalculatedAt:     redacted.CalculatedAt,
			IntegrityDigest:  redacted.IntegrityDigest,
			Scenario:         redacted.Scenario,
			ScenarioRevision: redacted.ScenarioRevision,
			Months:           redacted.Months,
			EffectivePlan:    redacted.EffectivePlan,
			HistorySource:    redacted.HistorySource,
			History:          redacted.History,
			Quotes:           redacted.Quotes,
			RentalMarkets:    redacted.RentalMarkets,
			AccountSources:   redacted.AccountSources,
			BudgetCashSource: redacted.BudgetCashSource,
			Rows:             redacted.Rows,
		}
		if _, err := ReplayForecast(ctx, replayCandidate); err == nil {
			res.Findings = append(res.Findings, fmt.Sprintf("%s: ReplayForecast unexpectedly accepted redacted receipt", label))
		}
	}

	checkRedacted("nil_policy", nil)
	for i, rp := range cfg.RestrictedPolicies {
		compiled, err := CompileVisibilityPolicy(rp)
		if err != nil {
			return res, fmt.Errorf("compile restricted policy[%d]: %w", i, err)
		}
		if compiled.IsFull() {
			return res, contractjson.Invalid(fmt.Errorf("restricted policy[%d] compiled to unrestricted full", i))
		}
		checkRedacted(fmt.Sprintf("policy[%d]", i), compiled)
	}

	res.Passed = len(res.Findings) == 0
	return res, nil
}

func checkNoCanaryLeak(res *VisibilityAdversarialCheckResult, surface string, payload []byte, tokens []string) {
	text := string(payload)
	for _, tok := range tokens {
		if tok != "" && strings.Contains(text, tok) {
			res.Findings = append(res.Findings, fmt.Sprintf("%s leaked canary token %q", surface, tok))
		}
	}
}

func containsAuditTarget(entries []AuditLogEntry, target AuditLogTargetRef) bool {
	for _, e := range entries {
		if e.TargetRef.Domain == target.Domain && slices.Equal(e.TargetRef.KeyParts, target.KeyParts) {
			return true
		}
	}
	return false
}

func stampAuditRevisionRecordedAt(
	ctx context.Context,
	h *Household,
	revCollection string,
	entityParts []string,
	rev int64,
	recordedAt time.Time,
) error {
	parts := append(slices.Clone(entityParts), storage.FormatRevisionKey(rev))
	key := household.Key{Collection: revCollection, Parts: parts}
	return h.db.Update(ctx, func(tx household.Writer) error {
		raw, err := tx.Get(key)
		if err != nil {
			return err
		}
		var rec storage.RevisionRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return err
		}
		env, err := storage.DecodeVersioned[json.RawMessage]([]byte(rec.Envelope), 1, nil)
		if err != nil {
			return err
		}
		env.RecordedAt = normalizeTxNow(recordedAt).Format(time.RFC3339Nano)
		envJSON, err := storage.EncodeEnvelope(env)
		if err != nil {
			return err
		}
		rec.Envelope = string(envJSON)
		updated, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		return tx.Put(key, updated)
	})
}

func defaultVisibilityAdversarialReceipt() ForecastReceipt {
	plan := Plan{
		Age:                new(40.0),
		RetirementAge:      new(65.0),
		LifeExpectancy:     new(90.0),
		Years:              30,
		DesiredAnnualSpend: new(USDFromCents(3_600_000)),
		SafeWithdrawalRate: new(0.04),
		InflationRate:      new(0.02),
		Stocks: Stocks{
			InitialValue:           USDFromCents(2_500_000),
			MonthlyContribution:    USDFromCents(30_000),
			AnnualAppreciationRate: 0.05,
		},
		Cash: &Cash{
			InitialValue:           USDFromCents(500_000),
			MonthlyContribution:    USDFromCents(10_000),
			AnnualAppreciationRate: 0.01,
		},
	}
	rawPlan, err := json.Marshal(plan)
	if err != nil {
		panic(fmt.Sprintf("marshal adversarial fixture plan: %v", err))
	}
	enginePlan, err := planwire.ToEngine(rawPlan)
	if err != nil {
		panic(fmt.Sprintf("convert adversarial fixture plan: %v", err))
	}
	history, err := invest.BundledHistory()
	if err != nil {
		panic(fmt.Sprintf("load bundled history for adversarial fixture: %v", err))
	}
	history.AsOf = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	inputs := invest.ForecastInputs{
		Scenario: storage.Scenario{
			ID:       "default",
			Revision: 1,
			Input:    enginePlan,
		},
		History: history,
	}
	evidence := invest.MarketEvidence{
		HistorySource: "bundled",
		Quotes:        map[string]storage.Quote{},
	}
	receipt, err := makeForecastReceipt(context.Background(), inputs, 1, evidence, nil, nil)
	if err != nil {
		panic(fmt.Sprintf("build adversarial fixture receipt: %v", err))
	}
	return receipt
}
