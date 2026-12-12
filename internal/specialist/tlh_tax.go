package specialist

// FederalTLHTaxParams2026 is a transitional compatibility view over TaxRulesYear
// retained until equity_comp_projection.go and real_estate_projection.go migrate
// directly to TaxRulesYear in Slice 3 (#643).
type FederalTLHTaxParams2026 struct {
	StandardDeductionCents int64
	CapitalLossCapCents    int64
	LTCG0TopCents          int64
	LTCG15TopCents         int64
	NIITThresholdCents     int64
	NIITRateBps            int64 // 380 for 3.8%
	OrdinaryBrackets       []FederalBracket2026
}

// FederalBracket2026 represents one progressive ordinary income tax bracket.
// UpToCents == 0 indicates the top unbounded bracket (37%).
type FederalBracket2026 struct {
	UpToCents int64
	RateBps   int64
}

// LoadFederalTLHTaxParams2026 delegates 2026 federal tax parameter resolution
// directly to ResolveTaxRulesYear.
func LoadFederalTLHTaxParams2026(filingStatus string) (FederalTLHTaxParams2026, error) {
	rules, err := ResolveTaxRulesYear(retirementTaxBaseYear, filingStatus, 0)
	if err != nil {
		return FederalTLHTaxParams2026{}, err
	}
	brackets := make([]FederalBracket2026, 0, len(rules.OrdinaryBrackets))
	for _, b := range rules.OrdinaryBrackets {
		var capCents int64
		if !b.OpenEnded {
			capCents = b.UpToCents
		}
		brackets = append(brackets, FederalBracket2026{
			UpToCents: capCents,
			RateBps:   int64(b.RateBps),
		})
	}
	return FederalTLHTaxParams2026{
		StandardDeductionCents: rules.StandardDeductionCents,
		CapitalLossCapCents:    rules.CapitalLossCapCents,
		LTCG0TopCents:          rules.LTCGZeroBracketTopCents,
		LTCG15TopCents:         rules.LTCGFifteenBracketTopCents,
		NIITThresholdCents:     rules.NIITThresholdCents,
		NIITRateBps:            int64(rules.NIITRateBps),
		OrdinaryBrackets:       brackets,
	}, nil
}

// ComputeProgressiveOrdinaryTaxCents delegates progressive ordinary tax
// computation directly to TaxRulesYear.OrdinaryTaxCents.
func ComputeProgressiveOrdinaryTaxCents(taxableOrdinaryCents int64, brackets []FederalBracket2026) int64 {
	if taxableOrdinaryCents <= 0 {
		return 0
	}
	converted := make([]TaxBracketCents, len(brackets))
	for i, b := range brackets {
		converted[i] = TaxBracketCents{
			UpToCents: b.UpToCents,
			OpenEnded: b.UpToCents == 0,
			RateBps:   int(b.RateBps),
		}
	}
	tax, err := (TaxRulesYear{OrdinaryBrackets: converted}).OrdinaryTaxCents(taxableOrdinaryCents)
	if err != nil {
		return 0
	}
	return tax
}

// ComputeStackedLTCGTaxCents delegates stacked LTCG computation directly to
// TaxRulesYear.LTCGTaxCents.
func ComputeStackedLTCGTaxCents(taxableOrdinaryCents, netLTCGCents, top0Cents, top15Cents int64) int64 {
	if netLTCGCents <= 0 {
		return 0
	}
	if taxableOrdinaryCents < 0 {
		taxableOrdinaryCents = 0
	}
	tax, err := (TaxRulesYear{
		LTCGZeroBracketTopCents:    top0Cents,
		LTCGFifteenBracketTopCents: top15Cents,
	}).LTCGTaxCents(taxableOrdinaryCents, netLTCGCents)
	if err != nil {
		return 0
	}
	return tax
}

// ComputeNIITCents delegates IRC §1411 NIIT computation directly to
// TaxRulesYear.NIITTaxCents.
func ComputeNIITCents(magiCents, niiCents, thresholdCents, rateBps int64) int64 {
	if magiCents <= thresholdCents || niiCents <= 0 || rateBps <= 0 {
		return 0
	}
	tax, err := (TaxRulesYear{
		NIITThresholdCents: thresholdCents,
		NIITRateBps:        int(rateBps),
	}).NIITTaxCents(magiCents, niiCents)
	if err != nil {
		return 0
	}
	return tax
}
