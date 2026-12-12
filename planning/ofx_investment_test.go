package planning_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

const syntheticOFX102Investment = `OFXHEADER:100
DATA:OFXSGML
VERSION:102
SECURITY:NONE
ENCODING:USASCII
CHARSET:1252
COMPRESSION:NONE
OLDFILEUID:NONE
NEWFILEUID:NONE

<OFX>
<SIGNONMSGSRSV1>
<SONRS>
<STATUS>
<CODE>0
<SEVERITY>INFO
</STATUS>
<DTSERVER>20260331160000
<LANGUAGE>ENG
</SONRS>
</SIGNONMSGSRSV1>
<INVSTMTMSGSRSV1>
<INVSTMTTRNRS>
<TRNUID>1001
<STATUS>
<CODE>0
<SEVERITY>INFO
</STATUS>
<INVSTMTRS>
<DTASOF>20260331160000
<CURDEF>USD
<INVACCTFROM>
<BROKERID>synthetic-broker.example
<ACCTID>OFX-ACCT-1001
</INVACCTFROM>
<INVTRANLIST>
<DTSTART>20260101000000
<DTEND>20260331235959
<BUYSTOCK>
<INVBUY>
<INVTRAN>
<FITID>ofx-buy-vti-1
<DTTRADE>20260110120000
<DTSETTLE>20260112120000
<MEMO>Buy VTI ETF
</INVTRAN>
<SECID>
<UNIQUEID>922908769
<UNIQUEIDTYPE>CUSIP
</SECID>
<UNITS>5.500000
<UNITPRICE>240.1000
<COMMISSION>1.00
<FEES>0.07
<TOTAL>-1321.62
<SUBACCTSEC>CASH
<SUBACCTFUND>CASH
</INVBUY>
<BUYTYPE>BUY
</BUYSTOCK>
<BUYMF>
<INVBUY>
<INVTRAN>
<FITID>ofx-buymf-1
<DTTRADE>20260115160000.000[-5:EST]
<MEMO>Buy VTSAX Mutual Fund
</INVTRAN>
<SECID>
<UNIQUEID>921908109
<UNIQUEIDTYPE>CUSIP
</SECID>
<UNITS>2
<UNITPRICE>125.00
<LOAD>0.00
<TOTAL>-250.00
<SUBACCTSEC>CASH
<SUBACCTFUND>CASH
</INVBUY>
<BUYTYPE>BUY
</BUYMF>
<INCOME>
<INVTRAN>
<FITID>ofx-div-1
<DTTRADE>20260201120000
<MEMO>VTI Cash Dividend
</INVTRAN>
<SECID>
<UNIQUEID>922908769
<UNIQUEIDTYPE>CUSIP
</SECID>
<INCOMETYPE>DIV
<TOTAL>42.15
<SUBACCTSEC>CASH
<SUBACCTFUND>CASH
</INCOME>
<REINVEST>
<INVTRAN>
<FITID>ofx-drip-1
<DTTRADE>20260215120000
<MEMO>VTI Dividend Reinvestment
</INVTRAN>
<SECID>
<UNIQUEID>922908769
<UNIQUEIDTYPE>CUSIP
</SECID>
<INCOMETYPE>DIV
<TOTAL>-62.50
<SUBACCTSEC>CASH
<UNITS>0.25
<UNITPRICE>250.00
<COMMISSION>0.00
</REINVEST>
<INCOME>
<INVTRAN>
<FITID>ofx-int-1
<DTTRADE>20260228120000
<MEMO>Core Cash Sweep Interest
</INVTRAN>
<SECID>
<UNIQUEID>CASH00001
<UNIQUEIDTYPE>CUSIP
</SECID>
<INCOMETYPE>INTEREST
<TOTAL>10.07
<SUBACCTSEC>CASH
<SUBACCTFUND>CASH
</INCOME>
<SELLSTOCK>
<INVSELL>
<INVTRAN>
<FITID>ofx-sell-vti-1
<DTTRADE>20260310120000
<MEMO>Sell VTI ETF
</INVTRAN>
<SECID>
<UNIQUEID>922908769
<UNIQUEIDTYPE>CUSIP
</SECID>
<UNITS>-12
<UNITPRICE>260.00
<COMMISSION>1.20
<TOTAL>3118.80
<SUBACCTSEC>CASH
<SUBACCTFUND>CASH
</INVSELL>
<SELLTYPE>SELL
</SELLSTOCK>
<SELLMF>
<INVSELL>
<INVTRAN>
<FITID>ofx-sellmf-1
<DTTRADE>20260315160000
<MEMO>Sell VTSAX Mutual Fund
</INVTRAN>
<SECID>
<UNIQUEID>921908109
<UNIQUEIDTYPE>CUSIP
</SECID>
<UNITS>-1
<UNITPRICE>130.00
<FEES>0.00
<TOTAL>130.00
<SUBACCTSEC>CASH
<SUBACCTFUND>CASH
</INVSELL>
<SELLTYPE>SELL
</SELLMF>
</INVTRANLIST>
<INVPOSLIST>
<POSSTOCK>
<INVPOS>
<SECID>
<UNIQUEID>922908769
<UNIQUEIDTYPE>CUSIP
</SECID>
<HELDINACCT>CASH
<POSTYPE>LONG
<UNITS>3.75
<UNITPRICE>270.00
<MKTVAL>1012.50
<DTPRICEASOF>20260331160000
</INVPOS>
</POSSTOCK>
<POSMF>
<INVPOS>
<SECID>
<UNIQUEID>921908109
<UNIQUEIDTYPE>CUSIP
</SECID>
<HELDINACCT>CASH
<POSTYPE>LONG
<UNITS>1
<UNITPRICE>130.00
<MKTVAL>130.00
<DTPRICEASOF>20260331160000
</INVPOS>
</POSMF>
</INVPOSLIST>
</INVSTMTRS>
</INVSTMTTRNRS>
</INVSTMTMSGSRSV1>
<SECLISTMSGSRSV1>
<SECLIST>
<STOCKINFO>
<SECINFO>
<SECID>
<UNIQUEID>922908769
<UNIQUEIDTYPE>CUSIP
</SECID>
<SECNAME>VANGUARD TOTAL STOCK MARKET ETF
<TICKER>vti
</SECINFO>
</STOCKINFO>
<MFINFO>
<SECINFO>
<SECID>
<UNIQUEID>921908109
<UNIQUEIDTYPE>CUSIP
</SECID>
<SECNAME>VANGUARD TOTAL STOCK MARKET INDEX FUND
</SECINFO>
</MFINFO>
<OTHERINFO>
<SECINFO>
<SECID>
<UNIQUEID>CASH00001
<UNIQUEIDTYPE>CUSIP
</SECID>
<SECNAME>CORE SETTLED CASH SWEEP
<TICKER>CORECASH
</SECINFO>
</OTHERINFO>
</SECLIST>
</SECLISTMSGSRSV1>
</OFX>
`

const syntheticOFX220OverlapXML = `<?xml version="1.0" encoding="UTF-8"?>
<?OFX OFXHEADER="200" VERSION="220" SECURITY="NONE" OLDFILEUID="NONE" NEWFILEUID="NONE"?>
<OFX>
  <INVSTMTMSGSRSV1>
    <INVSTMTTRNRS>
      <TRNUID>1002</TRNUID>
      <INVSTMTRS>
        <DTASOF>20260401160000</DTASOF>
        <CURDEF>USD</CURDEF>
        <INVACCTFROM>
          <BROKERID>synthetic-broker.example</BROKERID>
          <ACCTID>OFX-ACCT-1001</ACCTID>
        </INVACCTFROM>
        <INVTRANLIST>
          <DTSTART>20260201000000</DTSTART>
          <DTEND>20260401235959</DTEND>
          <INCOME>
            <INVTRAN>
              <FITID>ofx-div-1</FITID>
              <DTTRADE>20260201120000</DTTRADE>
              <MEMO>VTI Cash Dividend</MEMO>
            </INVTRAN>
            <SECID>
              <UNIQUEID>922908769</UNIQUEID>
              <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
            </SECID>
            <INCOMETYPE>DIV</INCOMETYPE>
            <TOTAL>42.15</TOTAL>
          </INCOME>
          <INCOME>
            <INVTRAN>
              <FITID>ofx-int-1</FITID>
              <DTTRADE>20260228120000</DTTRADE>
              <MEMO>Core Cash Sweep Interest</MEMO>
            </INVTRAN>
            <SECID>
              <UNIQUEID>CASH00001</UNIQUEID>
              <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
            </SECID>
            <INCOMETYPE>INTEREST</INCOMETYPE>
            <TOTAL>10.07</TOTAL>
          </INCOME>
          <INCOME>
            <INVTRAN>
              <FITID>ofx-int-2</FITID>
              <DTTRADE>20260331120000</DTTRADE>
              <MEMO>March Cash Sweep Interest</MEMO>
            </INVTRAN>
            <SECID>
              <UNIQUEID>CASH00001</UNIQUEID>
              <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
            </SECID>
            <INCOMETYPE>INTEREST</INCOMETYPE>
            <TOTAL>12.34</TOTAL>
          </INCOME>
        </INVTRANLIST>
        <INVPOSLIST>
          <POSSTOCK>
            <INVPOS>
              <SECID>
                <UNIQUEID>922908769</UNIQUEID>
                <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
              </SECID>
              <POSTYPE>LONG</POSTYPE>
              <UNITS>3.75</UNITS>
              <UNITPRICE>260.00</UNITPRICE>
              <MKTVAL>975.00</MKTVAL>
              <DTPRICEASOF>20260331</DTPRICEASOF>
            </INVPOS>
          </POSSTOCK>
          <POSMF>
            <INVPOS>
              <SECID>
                <UNIQUEID>921908109</UNIQUEID>
                <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
              </SECID>
              <POSTYPE>LONG</POSTYPE>
              <UNITS>1</UNITS>
              <UNITPRICE>130.00</UNITPRICE>
              <MKTVAL>130.00</MKTVAL>
              <DTPRICEASOF>20260331</DTPRICEASOF>
            </INVPOS>
          </POSMF>
        </INVPOSLIST>
      </INVSTMTRS>
    </INVSTMTTRNRS>
  </INVSTMTMSGSRSV1>
  <SECLISTMSGSRSV1>
    <SECLIST>
      <STOCKINFO>
        <SECINFO>
          <SECID>
            <UNIQUEID>922908769</UNIQUEID>
            <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
          </SECID>
          <SECNAME>VANGUARD TOTAL STOCK MARKET ETF</SECNAME>
          <TICKER>VTI</TICKER>
        </SECINFO>
      </STOCKINFO>
      <MFINFO>
        <SECINFO>
          <SECID>
            <UNIQUEID>921908109</UNIQUEID>
            <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
          </SECID>
          <SECNAME>VANGUARD TOTAL STOCK MARKET INDEX FUND</SECNAME>
          <TICKER>VTSAX</TICKER>
        </SECINFO>
      </MFINFO>
      <OTHERINFO>
        <SECINFO>
          <SECID>
            <UNIQUEID>CASH00001</UNIQUEID>
            <UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE>
          </SECID>
          <SECNAME>CORE SETTLED CASH SWEEP</SECNAME>
          <TICKER>CORECASH</TICKER>
        </SECINFO>
      </OTHERINFO>
    </SECLIST>
  </SECLISTMSGSRSV1>
</OFX>
`

func newTestOFXBrokerageHousehold(t *testing.T, id string) (*planning.Household, planning.InvestmentAccountDetail) {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	basis := planning.USDFromCents(200000) // $2,000.00
	lot := &planning.BrokerageLot{ID: "lot-open-1", Acquired: "2024-06-15"}
	lot.SetQuantity(planning.WholeShares(10))
	acct, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          id,
			Name:        "OFX Taxable Brokerage",
			Kind:        "brokerage",
			Owners:      []string{"Finch"},
			Institution: "Synthetic Broker",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(1200000)), // $10,000 cash + $2,000 VTI
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(1000000)},
				{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(200000), CostBasis: &basis, Lot: lot},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, acct
}

func TestOFXInvestmentSGMLAndXMLEndToEnd(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestOFXBrokerageHousehold(t, "ofx-broker")

	aliases := map[string]string{"921908109": "vtsax"} // lower-case normalized to VTSAX

	// 1. Default IRC §1012 spec_id without lotSelections -> sells report needs-lot-selection, ready=false.
	prevNoSel, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		Statement:       syntheticOFX102Investment,
		SecurityAliases: aliases,
	})
	if err != nil {
		t.Fatalf("preview OFX 1.02: %v", err)
	}
	if prevNoSel.Ready || prevNoSel.CSVPreset != "" || len(prevNoSel.Rows) != 7 {
		t.Fatalf("unexpected OFX preview: ready=%v preset=%q rows=%d", prevNoSel.Ready, prevNoSel.CSVPreset, len(prevNoSel.Rows))
	}
	if prevNoSel.Rows[5].Status != "needs-lot-selection" || prevNoSel.Rows[6].Status != "needs-lot-selection" {
		t.Fatalf("expected both sells to need lot selection, got %q and %q", prevNoSel.Rows[5].Status, prevNoSel.Rows[6].Status)
	}
	if prevNoSel.Rows[0].CSVLine != 0 || prevNoSel.Rows[0].ActivityID != "ofx-buy-vti-1" || prevNoSel.Rows[0].Symbol != "VTI" {
		t.Fatalf("unexpected buy row: %+v", prevNoSel.Rows[0])
	}
	if prevNoSel.Rows[1].Symbol != "VTSAX" {
		t.Fatalf("expected securityAliases override to resolve VTSAX, got %q", prevNoSel.Rows[1].Symbol)
	}

	// 2. Import OFX 1.02 SGML with explicit spec_id lotSelections -> atomic commit + exact basis/gain + positionReconciliation.
	impReq := planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		Statement:       syntheticOFX102Investment,
		SecurityAliases: aliases,
		LotReliefPolicy: "spec_id",
		LotSelections: map[string][]planning.BrokerageLotSelection{
			"ofx-sell-vti-1": {
				{LotID: "lot-open-1", Shares: planning.WholeShares(10)},
				{LotID: "ofx-buy-vti-1", Shares: planning.WholeShares(2)},
			},
			"ofx-sellmf-1": {
				{LotID: "ofx-buymf-1", Shares: planning.WholeShares(1)},
			},
		},
	}
	imp, err := h.ImportBrokerageStatement(ctx, impReq)
	if err != nil {
		t.Fatalf("import OFX 1.02: %v", err)
	}
	if !imp.Ready || imp.AppliedCount != 7 || imp.DuplicateCount != 0 || imp.Revision != 9 {
		t.Fatalf("unexpected OFX import result: %+v", imp)
	}
	// Independently derived lot relief checks:
	// Leg 1: 10 sh from lot-open-1 (basis $2,000.00, comm $1.00, gain $599.00, long)
	// Leg 2: 2 sh from ofx-buy-vti-1 (basis $480.59, comm $0.20, gain $39.21, short)
	vtiRelief := imp.Rows[5].LotRelief
	if len(vtiRelief) != 2 {
		t.Fatalf("expected 2 lot relief legs on VTI sell, got %+v", vtiRelief)
	}
	if vtiRelief[0].AllocatedBasis.Cents() != 200000 || vtiRelief[0].RealizedGain.Cents() != 59900 || vtiRelief[0].Term != "long" {
		t.Fatalf("unexpected VTI leg 1 relief: %+v", vtiRelief[0])
	}
	if vtiRelief[1].AllocatedBasis.Cents() != 48059 || vtiRelief[1].RealizedGain.Cents() != 3921 || vtiRelief[1].Term != "short" {
		t.Fatalf("unexpected VTI leg 2 relief: %+v", vtiRelief[1])
	}
	mfRelief := imp.Rows[6].LotRelief
	if len(mfRelief) != 1 || mfRelief[0].AllocatedBasis.Cents() != 12500 || mfRelief[0].RealizedGain.Cents() != 500 || mfRelief[0].Term != "short" {
		t.Fatalf("unexpected VTSAX relief: %+v", mfRelief)
	}

	// Verify INVPOSLIST positionReconciliation against post-import tracked lots.
	if len(imp.PositionReconciliation) != 2 {
		t.Fatalf("expected 2 positionReconciliation entries, got %+v", imp.PositionReconciliation)
	}
	// Sorted by symbol: VTI, VTSAX.
	recVTI := imp.PositionReconciliation[0]
	if recVTI.Symbol != "VTI" || recVTI.Status != "matched" || recVTI.ReportedShares.String() != "3.75" || recVTI.TrackedShares.String() != "3.75" {
		t.Fatalf("unexpected VTI reconciliation: %+v", recVTI)
	}
	if recVTI.ReportedMarketValue.Cents() != 101250 || recVTI.TrackedMarketValue.Cents() != 97500 || recVTI.MarketValueDifference.Cents() != 3750 {
		t.Fatalf("unexpected VTI market value reconciliation: %+v", recVTI)
	}
	recMF := imp.PositionReconciliation[1]
	if recMF.Symbol != "VTSAX" || recMF.Status != "matched" || recMF.ReportedShares.String() != "1" || recMF.TrackedShares.String() != "1" || recMF.MarketValueDifference.Cents() != 0 {
		t.Fatalf("unexpected VTSAX reconciliation: %+v", recMF)
	}

	// Verify final settled cash = $11,729.40 (1172940 cents).
	after, err := h.InvestmentAccount(ctx, acct.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	var gotCash int64
	for _, hold := range after.Account.Holdings {
		if hold.AssetClass == "cash" && hold.Lot == nil {
			gotCash = hold.Value.Cents()
		}
	}
	if gotCash != 1172940 {
		t.Fatalf("want closing cash 1172940 cents, got %d cents", gotCash)
	}

	// 3. Re-importing identical OFX 1.02 SGML produces 0 applied and 7 duplicates.
	reimpReq := impReq
	reimpReq.Revision = imp.Revision
	reimp, err := h.ImportBrokerageStatement(ctx, reimpReq)
	if err != nil {
		t.Fatalf("re-import OFX 1.02: %v", err)
	}
	if !reimp.Ready || reimp.AppliedCount != 0 || reimp.DuplicateCount != 7 || reimp.Revision != imp.Revision {
		t.Fatalf("unexpected re-import result: %+v", reimp)
	}

	// 4. Overlapping OFX 2.20 XML statement deduplicates old FITIDs and applies only the new FITID.
	ovImp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  imp.Revision,
		Statement: syntheticOFX220OverlapXML,
	})
	if err != nil {
		t.Fatalf("import overlapping OFX 2.20 XML: %v", err)
	}
	if !ovImp.Ready || ovImp.AppliedCount != 1 || ovImp.DuplicateCount != 2 || ovImp.Revision != 10 {
		t.Fatalf("unexpected overlapping OFX 2.20 XML result: %+v", ovImp)
	}
	if ovImp.Rows[0].Status != "duplicate" || ovImp.Rows[1].Status != "duplicate" || ovImp.Rows[2].Status != "new" {
		t.Fatalf("unexpected overlapping row statuses: %+v", ovImp.Rows)
	}
	if len(ovImp.PositionReconciliation) != 2 || ovImp.PositionReconciliation[0].Status != "matched" || ovImp.PositionReconciliation[0].MarketValueDifference.Cents() != 0 {
		t.Fatalf("expected exact $0.00 market value match on OFX 2.20 XML: %+v", ovImp.PositionReconciliation)
	}

	// 5. Conflicting terms for an existing native FITID fails closed as conflict.
	conflictXML := strings.Replace(syntheticOFX220OverlapXML, "<TOTAL>10.07</TOTAL>", "<TOTAL>11.00</TOTAL>", 1)
	confPrev, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  ovImp.Revision,
		Statement: conflictXML,
	})
	if err != nil {
		t.Fatalf("conflict preview: %v", err)
	}
	if confPrev.Ready || confPrev.Rows[1].Status != "conflict" {
		t.Fatalf("expected conflict on altered existing FITID, got %+v", confPrev)
	}
}

func TestOFXInvestmentLotReliefPolicies(t *testing.T) {
	for _, policy := range []string{"fifo", "lifo", "hifo"} {
		t.Run(policy, func(t *testing.T) {
			ctx := t.Context()
			h, acct := newTestOFXBrokerageHousehold(t, "ofx-policy-"+policy)
			imp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
				Account:         acct.Account.ID,
				Revision:        acct.Revision,
				Statement:       syntheticOFX102Investment,
				SecurityAliases: map[string]string{"921908109": "VTSAX"},
				LotReliefPolicy: policy,
			})
			if err != nil {
				t.Fatalf("policy %s import failed: %v", policy, err)
			}
			if !imp.Ready || imp.AppliedCount != 7 {
				t.Fatalf("policy %s unexpected result: %+v", policy, imp)
			}
			legs := imp.Rows[5].LotRelief
			if len(legs) < 2 {
				t.Fatalf("policy %s expected multi-lot relief, got %+v", policy, legs)
			}
			switch policy {
			case "fifo":
				// Oldest lot first: lot-open-1 (10 sh) then ofx-buy-vti-1 (2 sh).
				if legs[0].LotID != "lot-open-1" || legs[1].LotID != "ofx-buy-vti-1" {
					t.Fatalf("fifo order mismatch: %+v", legs)
				}
			case "lifo":
				// Newest lot first: ofx-drip-1 (0.25 sh), ofx-buy-vti-1 (5.5 sh), lot-open-1 (6.25 sh).
				if len(legs) != 3 || legs[0].LotID != "ofx-drip-1" || legs[1].LotID != "ofx-buy-vti-1" || legs[2].LotID != "lot-open-1" {
					t.Fatalf("lifo order mismatch: %+v", legs)
				}
			case "hifo":
				// Highest basis per share first: ofx-drip-1 ($250/sh), ofx-buy-vti-1 ($240.29/sh), lot-open-1 ($200/sh).
				if len(legs) != 3 || legs[0].LotID != "ofx-drip-1" || legs[1].LotID != "ofx-buy-vti-1" || legs[2].LotID != "lot-open-1" {
					t.Fatalf("hifo order mismatch: %+v", legs)
				}
			}
		})
	}
}

func TestOFXInvestmentSecurityResolutionAndBankRejection(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestOFXBrokerageHousehold(t, "ofx-resolve")

	// 1. Missing TICKER in SECLIST and no securityAliases -> fail closed at /statement.
	_, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: syntheticOFX102Investment,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "unresolved OFX security") || !strings.Contains(err.Error(), "921908109") {
		t.Fatalf("expected unresolved CUSIP message, got: %v", err)
	}

	// 2. Bank-only BANKMSGSRSV1 rejected cleanly directing caller to preview-bank-statement.
	bankOFX := `<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>123</BANKID><ACCTID>456</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20260105</DTPOSTED><TRNAMT>-10.07</TRNAMT><FITID>1</FITID><NAME>Coffee</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: bankOFX,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "preview-bank-statement") {
		t.Fatalf("expected direction to preview-bank-statement, got: %v", err)
	}

	// 3. Credit-card CREDITCARDMSGSRSV1 rejected cleanly directing caller to preview-bank-statement.
	ccOFX := `<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD</CURDEF><CCACCTFROM><ACCTID>456</ACCTID></CCACCTFROM><BANKTRANLIST></BANKTRANLIST></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>`
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: ccOFX,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "preview-bank-statement") {
		t.Fatalf("expected direction to preview-bank-statement, got: %v", err)
	}

	// 4. securityAliases combined with csvPreset fails closed at /securityAliases.
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		Statement:       syntheticFidelityCSV,
		CSVPreset:       "fidelity",
		SecurityAliases: map[string]string{"922908769": "VTI"},
	})
	assertInvalidPointer(t, err, "/securityAliases")

	// 5. Non-USD CURDEF rejected at /statement.
	cadOFX := strings.Replace(syntheticOFX220OverlapXML, "<CURDEF>USD</CURDEF>", "<CURDEF>CAD</CURDEF>", 1)
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: cadOFX,
	})
	assertInvalidPointer(t, err, "/statement")
}

func TestOFXInvestmentPositionReconciliationStates(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestOFXBrokerageHousehold(t, "ofx-recon")

	// Account currently holds 10 sh VTI ($2,000.00).
	// Statement has empty INVTRANLIST and INVPOSLIST with:
	// - VTI: 12.5 sh (share_mismatch vs 10 tracked)
	// - QQQ: 5 sh (missing_in_account; must NOT fabricate opening lot!)
	// - SPAXX: 1000 sh (excluded)
	// - OPT1 (POSOPT): 1 sh (excluded)
	posOnlyOFX := `<?xml version="1.0" encoding="UTF-8"?>
<OFX>
  <INVSTMTMSGSRSV1>
    <INVSTMTTRNRS>
      <INVSTMTRS>
        <DTASOF>20260331</DTASOF>
        <CURDEF>USD</CURDEF>
        <INVACCTFROM><BROKERID>b</BROKERID><ACCTID>a</ACCTID></INVACCTFROM>
        <INVPOSLIST>
          <POSSTOCK>
            <INVPOS>
              <SECID><UNIQUEID>922908769</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
              <POSTYPE>LONG</POSTYPE>
              <UNITS>12.5</UNITS>
              <MKTVAL>3250.00</MKTVAL>
              <DTPRICEASOF>20260331</DTPRICEASOF>
            </INVPOS>
          </POSSTOCK>
          <POSSTOCK>
            <INVPOS>
              <SECID><UNIQUEID>46090E103</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
              <POSTYPE>LONG</POSTYPE>
              <UNITS>5</UNITS>
              <MKTVAL>2500.00</MKTVAL>
              <DTPRICEASOF>20260331</DTPRICEASOF>
            </INVPOS>
          </POSSTOCK>
          <POSMF>
            <INVPOS>
              <SECID><UNIQUEID>31617H102</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
              <POSTYPE>LONG</POSTYPE>
              <UNITS>1000</UNITS>
              <MKTVAL>1000.00</MKTVAL>
            </INVPOS>
          </POSMF>
          <POSOPT>
            <INVPOS>
              <SECID><UNIQUEID>OPT999</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
              <POSTYPE>LONG</POSTYPE>
              <UNITS>1</UNITS>
              <MKTVAL>500.00</MKTVAL>
            </INVPOS>
          </POSOPT>
        </INVPOSLIST>
      </INVSTMTRS>
    </INVSTMTTRNRS>
  </INVSTMTMSGSRSV1>
  <SECLISTMSGSRSV1>
    <SECLIST>
      <STOCKINFO><SECINFO><SECID><UNIQUEID>922908769</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID><TICKER>VTI</TICKER></SECINFO></STOCKINFO>
      <STOCKINFO><SECINFO><SECID><UNIQUEID>46090E103</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID><TICKER>QQQ</TICKER></SECINFO></STOCKINFO>
      <MFINFO><SECINFO><SECID><UNIQUEID>31617H102</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID><SECNAME>FIDELITY GOVERNMENT MONEY MARKET</SECNAME><TICKER>SPAXX</TICKER></SECINFO></MFINFO>
      <OPTINFO><SECINFO><SECID><UNIQUEID>OPT999</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID><TICKER>VTI2606C</TICKER></SECINFO></OPTINFO>
    </SECLIST>
  </SECLISTMSGSRSV1>
</OFX>`

	res, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: posOnlyOFX,
	})
	if err != nil {
		t.Fatalf("position-only preview: %v", err)
	}
	if !res.Ready || len(res.Rows) != 0 || len(res.PositionReconciliation) != 4 {
		t.Fatalf("unexpected position-only preview: %+v", res)
	}
	bySym := map[string]planning.BrokeragePositionReconciliation{}
	for _, r := range res.PositionReconciliation {
		bySym[r.Symbol] = r
	}
	if bySym["VTI"].Status != "share_mismatch" || bySym["VTI"].ReportedShares.String() != "12.5" || bySym["VTI"].TrackedShares.String() != "10" {
		t.Fatalf("unexpected VTI share_mismatch: %+v", bySym["VTI"])
	}
	if bySym["QQQ"].Status != "missing_in_account" || bySym["QQQ"].ReportedShares.String() != "5" || bySym["QQQ"].TrackedShares.String() != "0" {
		t.Fatalf("unexpected QQQ missing_in_account: %+v", bySym["QQQ"])
	}
	if bySym["SPAXX"].Status != "excluded" || bySym["VTI2606C"].Status != "excluded" {
		t.Fatalf("expected SPAXX and VTI2606C excluded, got %+v and %+v", bySym["SPAXX"], bySym["VTI2606C"])
	}

	// Verify missing_in_statement when VTI is absent from INVPOSLIST.
	missingStmtOFX := strings.Replace(posOnlyOFX, `<POSSTOCK>
            <INVPOS>
              <SECID><UNIQUEID>922908769</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
              <POSTYPE>LONG</POSTYPE>
              <UNITS>12.5</UNITS>
              <MKTVAL>3250.00</MKTVAL>
              <DTPRICEASOF>20260331</DTPRICEASOF>
            </INVPOS>
          </POSSTOCK>`, "", 1)
	res2, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: missingStmtOFX,
	})
	if err != nil {
		t.Fatalf("missing_in_statement preview: %v", err)
	}
	foundMissing := false
	for _, r := range res2.PositionReconciliation {
		if r.Symbol == "VTI" && r.Status == "missing_in_statement" && r.ReportedShares == nil && r.TrackedShares.String() == "10" {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("expected VTI missing_in_statement, got %+v", res2.PositionReconciliation)
	}

	// Verify importing a position-only OFX never fabricates synthetic opening lots.
	imp, err := h.ImportBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: posOnlyOFX,
	})
	if err != nil || imp.AppliedCount != 0 || imp.Revision != acct.Revision {
		t.Fatalf("expected 0 writes on position-only import, got res=%+v err=%v", imp, err)
	}
	after, err := h.InvestmentAccount(ctx, acct.Account.ID)
	if err != nil || len(after.Account.Holdings) != 2 {
		t.Fatalf("account holdings should remain unchanged (no fabricated lots): %+v err=%v", after, err)
	}

	// Stale revision on position-only statement must still fail with ErrRevisionConflict.
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision + 1,
		Statement: posOnlyOFX,
	})
	if !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict on stale revision, got %v", err)
	}
}

func TestOFXInvestmentExclusionsAndDoSBounds(t *testing.T) {
	ctx := t.Context()
	h, acct := newTestOFXBrokerageHousehold(t, "ofx-bounds")

	// 1. Exclusions: SPAXX sweep, CGLONG income, SELLSHORT, and unsupported BUYOPT surface as unsupported-row.
	exclusionsOFX := `<?xml version="1.0" encoding="UTF-8"?>
<OFX>
  <INVSTMTMSGSRSV1>
    <INVSTMTTRNRS>
      <INVSTMTRS>
        <CURDEF>USD</CURDEF>
        <INVACCTFROM><BROKERID>b</BROKERID><ACCTID>a</ACCTID></INVACCTFROM>
        <INVTRANLIST>
          <BUYMF>
            <INVBUY>
              <INVTRAN><FITID>ex-spaxx</FITID><DTTRADE>20260110</DTTRADE></INVTRAN>
              <SECID><UNIQUEID>31617H102</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
              <UNITS>100</UNITS><UNITPRICE>1.00</UNITPRICE><TOTAL>-100.00</TOTAL>
            </INVBUY>
            <BUYTYPE>BUY</BUYTYPE>
          </BUYMF>
          <INCOME>
            <INVTRAN><FITID>ex-cg</FITID><DTTRADE>20260115</DTTRADE></INVTRAN>
            <SECID><UNIQUEID>922908769</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
            <INCOMETYPE>CGLONG</INCOMETYPE><TOTAL>25.00</TOTAL>
          </INCOME>
          <SELLSTOCK>
            <INVSELL>
              <INVTRAN><FITID>ex-short</FITID><DTTRADE>20260120</DTTRADE></INVTRAN>
              <SECID><UNIQUEID>922908769</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID>
              <UNITS>-1</UNITS><UNITPRICE>250.00</UNITPRICE><TOTAL>250.00</TOTAL>
            </INVSELL>
            <SELLTYPE>SELLSHORT</SELLTYPE>
          </SELLSTOCK>
          <BUYOPT>
            <INVTRAN><FITID>ex-opt</FITID><DTTRADE>20260125</DTTRADE></INVTRAN>
            <TOTAL>-150.00</TOTAL>
          </BUYOPT>
        </INVTRANLIST>
      </INVSTMTRS>
    </INVSTMTTRNRS>
  </INVSTMTMSGSRSV1>
  <SECLISTMSGSRSV1>
    <SECLIST>
      <MFINFO><SECINFO><SECID><UNIQUEID>31617H102</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID><TICKER>SPAXX</TICKER></SECINFO></MFINFO>
      <STOCKINFO><SECINFO><SECID><UNIQUEID>922908769</UNIQUEID><UNIQUEIDTYPE>CUSIP</UNIQUEIDTYPE></SECID><TICKER>VTI</TICKER></SECINFO></STOCKINFO>
    </SECLIST>
  </SECLISTMSGSRSV1>
</OFX>`
	exRes, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:   acct.Account.ID,
		Revision:  acct.Revision,
		Statement: exclusionsOFX,
	})
	if err != nil {
		t.Fatalf("exclusions preview: %v", err)
	}
	if exRes.Ready || len(exRes.Rows) != 4 {
		t.Fatalf("expected ready=false and 4 unsupported rows, got %+v", exRes)
	}
	for i, row := range exRes.Rows {
		if row.Status != "unsupported-row" || row.Reason == "" {
			t.Fatalf("row %d expected unsupported-row with reason, got %+v", i, row)
		}
	}

	// 2. Payload > 4 MiB rejected.
	huge := "<OFX>" + strings.Repeat(" ", (4<<20)+1) + "</OFX>"
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, Statement: huge,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "4 MiB") {
		t.Fatalf("expected 4 MiB cap error, got %v", err)
	}

	// 3. XML nesting depth > 32 rejected.
	deep := "<OFX>" + strings.Repeat("<A>", 35) + strings.Repeat("</A>", 35) + "</OFX>"
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, Statement: deep,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "nesting depth") {
		t.Fatalf("expected nesting depth error, got %v", err)
	}

	// 4. XML node count > 200,000 rejected.
	manyNodes := "<OFX>" + strings.Repeat("<X/>", 200001) + "</OFX>"
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, Statement: manyNodes,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "nodes") {
		t.Fatalf("expected max nodes error, got %v", err)
	}

	// 5. Transaction count > 10,000 rejected.
	manyTx := `<OFX><INVSTMTMSGSRSV1><INVSTMTTRNRS><INVSTMTRS><CURDEF>USD</CURDEF><INVACCTFROM><BROKERID>b</BROKERID><ACCTID>a</ACCTID></INVACCTFROM><INVTRANLIST>` +
		strings.Repeat(`<BUYOPT/>`, 10001) +
		`</INVTRANLIST></INVSTMTRS></INVSTMTTRNRS></INVSTMTMSGSRSV1></OFX>`
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, Statement: manyTx,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "transactions") {
		t.Fatalf("expected max transactions error, got %v", err)
	}

	// 6. XML DOCTYPE / ENTITY directives rejected in bare prologue, after <?xml...?>,
	// in OFXHEADER:100 header, and inside <OFX> with zero persisted writes.
	directiveCases := []struct {
		name string
		stmt string
	}{
		{
			name: "bare prologue DOCTYPE",
			stmt: `<!DOCTYPE OFX [<!ENTITY x "boom">]><OFX></OFX>`,
		},
		{
			name: "after xml declaration before OFX",
			stmt: strings.Replace(syntheticOFX220OverlapXML, `<?xml version="1.0" encoding="UTF-8"?>`, `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE OFX [<!ENTITY x "boom">]>`, 1),
		},
		{
			name: "after OFX PI before OFX",
			stmt: `<?OFX OFXHEADER="200" VERSION="220"?><!DOCTYPE OFX [<!ENTITY x "boom">]>` + syntheticOFX220OverlapXML[strings.Index(syntheticOFX220OverlapXML, "<OFX>"):],
		},
		{
			name: "ENTITY in OFXHEADER:100 header",
			stmt: strings.Replace(syntheticOFX102Investment, "OFXHEADER:100\n", "OFXHEADER:100\n<!entity x \"boom\">\n", 1),
		},
		{
			name: "DOCTYPE inside OFX XML body",
			stmt: strings.Replace(syntheticOFX220OverlapXML, "<OFX>", "<OFX><!DOCTYPE foo>", 1),
		},
		{
			name: "DOCTYPE inside OFX 1.x SGML body",
			stmt: strings.Replace(syntheticOFX102Investment, "<OFX>", "<OFX><!DOCTYPE foo>", 1),
		},
	}
	for _, tc := range directiveCases {
		t.Run(tc.name, func(t *testing.T) {
			req := planning.BrokerageStatementRequest{
				Account:         acct.Account.ID,
				Revision:        acct.Revision,
				Statement:       tc.stmt,
				SecurityAliases: map[string]string{"921908109": "VTSAX"},
			}
			_, err = h.PreviewBrokerageStatement(ctx, req)
			assertInvalidPointer(t, err, "/statement")
			if !strings.Contains(err.Error(), "XML directives") {
				t.Fatalf("expected XML directives error, got %v", err)
			}
			_, err = h.ImportBrokerageStatement(ctx, req)
			assertInvalidPointer(t, err, "/statement")
			after, getErr := h.InvestmentAccount(ctx, acct.Account.ID)
			if getErr != nil || after.Revision != acct.Revision {
				t.Fatalf("expected zero persisted writes on directive rejection: rev=%d->%d err=%v", acct.Revision, after.Revision, getErr)
			}
		})
	}

	// 6b. Exact depth boundary (32 accepted, 33 rejected), NUL/invalid UTF-8 rejected, BOM accepted.
	depth32Inv := strings.Replace(syntheticOFX220OverlapXML, "<OFX>", "<OFX><SIGNONMSGSRSV1>"+strings.Repeat("<A>", 30)+strings.Repeat("</A>", 30)+"</SIGNONMSGSRSV1>", 1)
	if prev32, err := h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, Statement: "\uFEFF" + depth32Inv,
	}); err != nil || !prev32.Ready {
		t.Fatalf("expected depth 32 brokerage OFX with BOM to succeed, got prev=%+v err=%v", prev32, err)
	}
	depth33Inv := strings.Replace(syntheticOFX220OverlapXML, "<OFX>", "<OFX><SIGNONMSGSRSV1>"+strings.Repeat("<A>", 31)+strings.Repeat("</A>", 31)+"</SIGNONMSGSRSV1>", 1)
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, Statement: depth33Inv,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "nesting depth") {
		t.Fatalf("expected nesting depth error at depth 33, got %v", err)
	}
	for _, badBytes := range []string{
		strings.Replace(syntheticOFX220OverlapXML, "VTI Cash Dividend", "VTI\x00Dividend", 1),
		strings.Replace(syntheticOFX220OverlapXML, "VTI Cash Dividend", "VTI\xffDividend", 1),
	} {
		_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
			Account: acct.Account.ID, Revision: acct.Revision, Statement: badBytes,
		})
		assertInvalidPointer(t, err, "/statement")
	}

	// 7. Duplicate FITID within the same OFX file rejected.
	dupFit := strings.Replace(syntheticOFX220OverlapXML, "<FITID>ofx-int-1</FITID>", "<FITID>ofx-div-1</FITID>", 1)
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account: acct.Account.ID, Revision: acct.Revision, Statement: dupFit,
	})
	assertInvalidPointer(t, err, "/statement")
	if !strings.Contains(err.Error(), "duplicate OFX FITID") {
		t.Fatalf("expected duplicate OFX FITID error, got %v", err)
	}

	// 8. Sub-cent nonzero price rejected.
	subCent := strings.Replace(syntheticOFX102Investment, "<UNITPRICE>240.1000", "<UNITPRICE>240.105", 1)
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		Statement:       subCent,
		SecurityAliases: map[string]string{"921908109": "VTSAX"},
	})
	assertInvalidPointer(t, err, "/statement")

	// 9. Inverted/mismatched BUYSTOCK TOTAL rejected.
	badTotal := strings.Replace(syntheticOFX102Investment, "<TOTAL>-1321.62", "<TOTAL>1321.62", 1)
	_, err = h.PreviewBrokerageStatement(ctx, planning.BrokerageStatementRequest{
		Account:         acct.Account.ID,
		Revision:        acct.Revision,
		Statement:       badTotal,
		SecurityAliases: map[string]string{"921908109": "VTSAX"},
	})
	assertInvalidPointer(t, err, "/statement")
}
