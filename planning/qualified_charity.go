package planning

// CharitablePayment identifies a direct IRA trustee payment. AppliedToRMD
// credits the source account's unpaid minimum. Unfunded never leaves the IRA.
type CharitablePayment struct {
	ID            string `json:"id"`
	SourceID      string `json:"sourceId"`
	OwnerID       string `json:"ownerId"`
	Date          string `json:"date"`
	Recipient     string `json:"recipient"`
	Requested     USD    `json:"requested"`
	PaidToCharity USD    `json:"paidToCharity"`
	AppliedToRMD  USD    `json:"appliedToRmd"`
	BeyondRMD     USD    `json:"beyondRmd"`
	Unfunded      USD    `json:"unfunded"`
}
type charitablePaymentRow struct {
	ID, SourceID, OwnerID, Date, Recipient                      string
	Requested, PaidToCharity, AppliedToRMD, BeyondRMD, Unfunded float64
}

func sameGiftMAGI(a, b *USD) bool { return a == b || a != nil && b != nil && *a == *b }

func (row forecastReportRow) decodeCharitablePayments(f *DistributionFunding) error {
	if row.GiftYearMAGI != nil {
		amount, err := projectedUSD(*row.GiftYearMAGI)
		if err != nil {
			return err
		}
		f.QualifiedCharitableYearMAGI = &amount
	}
	for _, r := range row.Gifts {
		gift := CharitablePayment{ID: r.ID, SourceID: r.SourceID, OwnerID: r.OwnerID, Date: r.Date, Recipient: r.Recipient}
		for _, pair := range []struct {
			dst *USD
			raw float64
		}{{&gift.Requested, r.Requested}, {&gift.PaidToCharity, r.PaidToCharity}, {&gift.AppliedToRMD, r.AppliedToRMD}, {&gift.BeyondRMD, r.BeyondRMD}, {&gift.Unfunded, r.Unfunded}} {
			value, err := projectedUSD(pair.raw)
			if err != nil {
				return err
			}
			*pair.dst = value
		}
		f.QualifiedCharitablePayments = append(f.QualifiedCharitablePayments, gift)
	}
	return nil
}
