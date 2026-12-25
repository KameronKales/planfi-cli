package planning

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func assertDataSourceInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	gotPtr, ok := InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("expected RFC 6901 pointer %q, got (%q, %v) from %v", wantPtr, gotPtr, ok, err)
	}
}

func TestSourceTargetRefAllKindsAndRoundTrip(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind          SourceTargetKind
		id            string
		wantRef       SourceTargetRef
		wantAssetKind AssetRefKind
		wantHasAsset  bool
	}{
		{SourceTargetBank, "checking-1", "bank:checking-1", "", false},
		{SourceTargetBank, "chase:checking 1", "bank:chase%3Achecking%201", "", false},
		{SourceTargetCard, "sapphire-reserve", "card:sapphire-reserve", "", false},
		{SourceTargetAccount, "vanguard-taxable", "account:vanguard-taxable", AssetRefAccount, true},
		{SourceTargetAccount, "A:B 1", "account:A%3AB%201", AssetRefAccount, true},
		{SourceTargetLoan, "mortgage-main", "loan:mortgage-main", "", false},
		{SourceTargetProperty, "home.main_1~v2", "property:home.main_1~v2", AssetRefProperty, true},
		{SourceTargetOther, "safe+box#1", "other:safe%2Bbox%231", AssetRefOther, true},
		{SourceTargetGrant, "rsu-2026", "grant:rsu-2026", AssetRefGrant, true},
		{SourceTargetEntity, "Jos\u00e9", "entity:Jos%C3%A9", AssetRefEntity, true},
		// Single-decode lossless round-trip for literal percent sequences.
		{SourceTargetAccount, "A%20B", "account:A%2520B", AssetRefAccount, true},
		{SourceTargetLoan, "100%", "loan:100%25", "", false},
		// All RFC 3986 unreserved characters remain literal.
		{SourceTargetBank, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~", "bank:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~", "", false},
	}

	for _, tc := range cases {
		if !tc.kind.IsValid() {
			t.Fatalf("expected kind %q to be valid", tc.kind)
		}
		gotAK, gotHasAK := tc.kind.ToAssetRefKind()
		if gotAK != tc.wantAssetKind || gotHasAK != tc.wantHasAsset {
			t.Fatalf("kind %q ToAssetRefKind() = (%q, %v), want (%q, %v)", tc.kind, gotAK, gotHasAK, tc.wantAssetKind, tc.wantHasAsset)
		}

		ref, err := FormatSourceTargetRef(tc.kind, tc.id)
		if err != nil {
			t.Fatalf("FormatSourceTargetRef(%q, %q) failed: %v", tc.kind, tc.id, err)
		}
		if ref != tc.wantRef {
			t.Fatalf("FormatSourceTargetRef(%q, %q) = %q, want %q", tc.kind, tc.id, ref, tc.wantRef)
		}

		parsed, err := ParseSourceTargetRef(string(ref))
		if err != nil {
			t.Fatalf("ParseSourceTargetRef(%q) failed: %v", ref, err)
		}
		if parsed != tc.wantRef || !parsed.IsValid() || parsed.IsEmpty() {
			t.Fatalf("ParseSourceTargetRef(%q) returned unexpected %q", ref, parsed)
		}
		gotKind, gotID, err := parsed.Split()
		if err != nil || gotKind != tc.kind || gotID != tc.id {
			t.Fatalf("Split(%q) = (%q, %q, %v), want (%q, %q, nil)", parsed, gotKind, gotID, err, tc.kind, tc.id)
		}
		if parsed.Kind() != tc.kind {
			t.Fatalf("Kind(%q) = %q, want %q", parsed, parsed.Kind(), tc.kind)
		}
		idVal, err := parsed.ID()
		if err != nil || idVal != tc.id {
			t.Fatalf("ID(%q) = (%q, %v), want (%q, nil)", parsed, idVal, err, tc.id)
		}

		// Byte-identical parity with AssetRef for shared kinds without mutating AssetRefKind.
		gotAsset, okAsset := parsed.AssetRef()
		if okAsset != tc.wantHasAsset {
			t.Fatalf("AssetRef(%q) ok = %v, want %v", parsed, okAsset, tc.wantHasAsset)
		}
		if okAsset {
			wantAsset, err := FormatAssetRef(tc.wantAssetKind, tc.id)
			if err != nil {
				t.Fatalf("FormatAssetRef(%q, %q) failed: %v", tc.wantAssetKind, tc.id, err)
			}
			if string(gotAsset) != string(wantAsset) || string(gotAsset) != string(parsed) {
				t.Fatalf("shared ref mismatch: SourceTargetRef=%q AssetRef=%q want=%q", parsed, gotAsset, wantAsset)
			}
		}

		// JSON round-trip.
		wire, err := json.Marshal(parsed)
		if err != nil {
			t.Fatalf("json.Marshal(%q) failed: %v", parsed, err)
		}
		var roundTripped SourceTargetRef
		if err := json.Unmarshal(wire, &roundTripped); err != nil {
			t.Fatalf("json.Unmarshal(%s) failed: %v", wire, err)
		}
		if !roundTripped.Equal(parsed) {
			t.Fatalf("JSON round-trip %q != %q", roundTripped, parsed)
		}
	}

	// Ensure AssetRefKind's 7 invariants remain completely untouched.
	for _, nonAsset := range []AssetRefKind{"bank", "card", "loan"} {
		if nonAsset.IsValid() {
			t.Fatalf("AssetRefKind must not accept %q", nonAsset)
		}
	}
	for _, nonTarget := range []SourceTargetKind{"policy", "doc"} {
		if nonTarget.IsValid() {
			t.Fatalf("SourceTargetKind must not accept %q", nonTarget)
		}
	}
}

func TestSourceTargetRefRejectsInvalidInputsAndSorts(t *testing.T) {
	t.Parallel()

	invalidFormat := []struct {
		name string
		kind SourceTargetKind
		id   string
	}{
		{"empty_kind", "", "x"},
		{"policy_kind", "policy", "p1"},
		{"doc_kind", "doc", "d1"},
		{"uppercase_kind", "Bank", "checking-1"},
		{"empty_id", SourceTargetBank, ""},
		{"whitespace_only", SourceTargetBank, "   "},
		{"leading_space", SourceTargetBank, " a"},
		{"trailing_space", SourceTargetBank, "a "},
		{"newline_control", SourceTargetBank, "a\nb"},
		{"nul_control", SourceTargetBank, "a\x00b"},
		{"invalid_utf8", SourceTargetBank, string([]byte{0xff, 0xfe})},
	}
	for _, tc := range invalidFormat {
		t.Run("format/"+tc.name, func(t *testing.T) {
			if _, err := FormatSourceTargetRef(tc.kind, tc.id); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("FormatSourceTargetRef(%q, %q) err = %v, want ErrInvalidInput", tc.kind, tc.id, err)
			}
		})
	}

	invalidParse := []string{
		"",
		"bank",
		"bank:",
		":abc",
		"policy:abc",
		"doc:abc",
		"Bank:abc",
		"bank:A:B",
		"bank:A B",
		"bank:%41",
		"bank:A%3aB",
		"bank:A%",
		"bank:A%2G",
		"bank:%20A",
		"bank:a%0Ab",
		"bank:%FF",
	}
	for _, raw := range invalidParse {
		if _, err := ParseSourceTargetRef(raw); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ParseSourceTargetRef(%q) err = %v, want ErrInvalidInput", raw, err)
		}
		if _, err := json.Marshal(SourceTargetRef(raw)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("json.Marshal(SourceTargetRef(%q)) err = %v, want ErrInvalidInput", raw, err)
		}
	}

	for _, raw := range []string{`null`, `123`, `true`, `{}`, `[]`, `""`, `"policy:1"`, `"bank:A:B"`} {
		var r SourceTargetRef
		if err := json.Unmarshal([]byte(raw), &r); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("json.Unmarshal(%s) err = %v, want ErrInvalidInput", raw, err)
		}
	}

	refs := []SourceTargetRef{
		"property:home",
		"bank:checking-1",
		"entity:alex",
		"account:vanguard",
		"loan:mortgage-1",
		"card:visa-1",
		"grant:rsu-1",
		"other:gold-1",
	}
	SortSourceTargetRefs(refs)
	want := []SourceTargetRef{
		"account:vanguard",
		"bank:checking-1",
		"card:visa-1",
		"entity:alex",
		"grant:rsu-1",
		"loan:mortgage-1",
		"other:gold-1",
		"property:home",
	}
	if !slices.Equal(refs, want) {
		t.Fatalf("SortSourceTargetRefs = %v, want %v", refs, want)
	}
}

func TestDataSourceTypesClosedEnumsAndCompositeKeys(t *testing.T) {
	t.Parallel()

	// Collection & schema version invariants.
	if DataSourceSchemaVersion != 1 || SyncCoverageSchemaVersion != 1 || SourceRecordSchemaVersion != 1 {
		t.Fatal("expected all A1 schema versions to equal 1")
	}
	if dataSourceCollection != "v1/datasource" || dataSourceRevisionCollection != "v1/datasourcerev" {
		t.Fatal("unexpected dataSource collection names")
	}
	if syncCoverageCollection != "v1/synccoverage" || syncCoverageRevisionCollection != "v1/synccoveragerev" {
		t.Fatal("unexpected syncCoverage collection names")
	}
	if sourceRecordCollection != "v1/sourcerecord" || sourceRecordRevisionCollection != "v1/sourcerecordrev" {
		t.Fatal("unexpected sourceRecord collection names")
	}

	// 8 DataSourceDomain values and default maxStaleDays.
	domainDefaults := map[DataSourceDomain]int{
		DataSourceDomainBalances:     7,
		DataSourceDomainTransactions: 7,
		DataSourceDomainPrices:       7,
		DataSourceDomainHoldings:     31,
		DataSourceDomainTaxLots:      31,
		DataSourceDomainStatements:   35,
		DataSourceDomainLiabilities:  35,
		DataSourceDomainPayroll:      35,
	}
	if len(domainDefaults) != 8 {
		t.Fatalf("expected 8 DataSourceDomains, got %d", len(domainDefaults))
	}
	for d, wantDays := range domainDefaults {
		if !d.IsValid() {
			t.Fatalf("domain %q should be valid", d)
		}
		if d.DefaultMaxStaleDays() != wantDays {
			t.Fatalf("domain %q DefaultMaxStaleDays() = %d, want %d", d, d.DefaultMaxStaleDays(), wantDays)
		}
		if d.IsGlobal() != (d == DataSourceDomainPrices) {
			t.Fatalf("domain %q IsGlobal() mismatch", d)
		}
	}
	if DataSourceDomain("unknown").IsValid() {
		t.Fatal("expected unknown DataSourceDomain to be invalid")
	}

	// 4 ValuationPolicy values.
	policies := []ValuationPolicy{
		ValuationPolicyObserved,
		ValuationPolicyDerived,
		ValuationPolicyEstimated,
		ValuationPolicyManualAttested,
	}
	for _, p := range policies {
		if !p.IsValid() {
			t.Fatalf("policy %q should be valid", p)
		}
	}
	if ValuationPolicy("guessed").IsValid() {
		t.Fatal("expected unknown ValuationPolicy to be invalid")
	}

	// 7 DataSourceKind values.
	kinds := []DataSourceKind{
		DataSourceKindAggregator,
		DataSourceKindStatementFile,
		DataSourceKindBrokerExport,
		DataSourceKindPayrollExport,
		DataSourceKindMarketFeed,
		DataSourceKindManual,
		DataSourceKindCustom,
	}
	for _, k := range kinds {
		if !k.IsValid() {
			t.Fatalf("kind %q should be valid", k)
		}
	}
	if DataSourceKind("scraper").IsValid() {
		t.Fatal("expected unknown DataSourceKind to be invalid")
	}

	// 6 SyncCoverageStatus values.
	storedStatuses := []SyncCoverageStatus{
		SyncCoverageStatusComplete,
		SyncCoverageStatusNoActivity,
		SyncCoverageStatusPartialFailure,
		SyncCoverageStatusStale,
		SyncCoverageStatusUnavailable,
		SyncCoverageStatusUnsupported,
	}
	for _, s := range storedStatuses {
		if !s.IsValid() {
			t.Fatalf("SyncCoverageStatus %q should be valid", s)
		}
	}
	if SyncCoverageStatus("never_synced").IsValid() {
		t.Fatal("never_synced must not be a stored SyncCoverageStatus")
	}

	// 8 EffectiveCoverageStatus values.
	effectiveStatuses := []EffectiveCoverageStatus{
		EffectiveCoverageComplete,
		EffectiveCoverageNoActivity,
		EffectiveCoverageIncompleteHistory,
		EffectiveCoveragePartialFailure,
		EffectiveCoverageStale,
		EffectiveCoverageUnavailable,
		EffectiveCoverageNeverSynced,
		EffectiveCoverageUnsupported,
	}
	for _, s := range effectiveStatuses {
		if !s.IsValid() {
			t.Fatalf("EffectiveCoverageStatus %q should be valid", s)
		}
	}
	if EffectiveCoverageStatus("unknown").IsValid() {
		t.Fatal("expected unknown EffectiveCoverageStatus to be invalid")
	}

	// 5 SourceRecordLifecycleState values.
	for _, st := range []SourceRecordLifecycleState{
		SourceRecordStatePending,
		SourceRecordStatePosted,
		SourceRecordStatePromoted,
		SourceRecordStateExpired,
		SourceRecordStateSuperseded,
	} {
		if !st.IsValid() {
			t.Fatalf("SourceRecordLifecycleState %q should be valid", st)
		}
	}

	// Composite keys.
	covGlobal, err := FormatSyncCoverageID("market-feed-1", DataSourceDomainPrices, "")
	if err != nil || covGlobal != "market-feed-1|prices|*" {
		t.Fatalf("FormatSyncCoverageID global = (%q, %v)", covGlobal, err)
	}
	covScoped, err := FormatSyncCoverageID("chase-agg", DataSourceDomainTransactions, "bank:checking-1")
	if err != nil || covScoped != "chase-agg|transactions|bank:checking-1" {
		t.Fatalf("FormatSyncCoverageID scoped = (%q, %v)", covScoped, err)
	}
	if _, err := FormatSyncCoverageID("market-feed-1", DataSourceDomainPrices, "account:vanguard"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected error for targetRef on global prices domain, got %v", err)
	}

	recID1, err := FormatSourceRecordID("chase-agg", DataSourceDomainTransactions, "tx|1:a")
	if err != nil || recID1 != "chase-agg|transactions|tx%7C1%3Aa" {
		t.Fatalf("FormatSourceRecordID = (%q, %v)", recID1, err)
	}
	recID2, err := FormatSourceRecordID("chase-agg", DataSourceDomainTransactions, "tx%7C1%3Aa")
	if err != nil || recID1 == recID2 {
		t.Fatalf("FormatSourceRecordID collision: %q vs %q (err=%v)", recID1, recID2, err)
	}
}

func TestDataSourceTypesCanonicalValidationAndEnvelopeParity(t *testing.T) {
	t.Parallel()

	stale5 := 5
	stale3 := 3
	globalRank := 10
	raw := `{
		"payload": {
			"id": "chase-agg",
			"name": "  Chase Aggregator Feed  ",
			"kind": "aggregator",
			"providerLabel": "  simplefin-bridge  ",
			"supportedDomains": ["transactions", "balances", "prices"],
			"valuationPolicy": "observed",
			"domainPolicies": {
				"prices": {
					"maxStaleDays": 5,
					"valuationPolicy": "observed",
					"globalAuthorityRank": 10
				}
			},
			"bindings": [
				{
					"targetRef": "card:sapphire",
					"externalAccountId": "ext-card-2",
					"supportedDomains": ["balances"],
					"domainAuthority": {"balances": 20}
				},
				{
					"targetRef": "bank:checking-1",
					"externalAccountId": "ext-chk-1",
					"bankAccountKind": "deposit",
					"bankId": "021000021",
					"supportedDomains": ["transactions", "balances"],
					"domainAuthority": {"balances": 20, "transactions": 20},
					"valuationPolicy": "observed",
					"maxStaleDays": 3
				}
			],
			"defaultMaxStaleDays": 7,
			"notes": "Read-only normalized aggregator feed.\n\tNo credentials stored."
		},
		"effectiveAt": "2026-06-01",
		"actorEntityId": "person-alex",
		"sourceDocId": "doc-setup-1"
	}`

	var req SaveDataSourceRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("SaveDataSourceRequest unmarshal failed: %v", err)
	}
	if req.Payload.Name != "Chase Aggregator Feed" {
		t.Fatalf("expected trimmed name, got %q", req.Payload.Name)
	}
	if req.Payload.ProviderLabel != "simplefin-bridge" {
		t.Fatalf("expected trimmed providerLabel, got %q", req.Payload.ProviderLabel)
	}
	if !slices.Equal(req.Payload.SupportedDomains, []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainPrices, DataSourceDomainTransactions}) {
		t.Fatalf("supportedDomains not canonically sorted: %v", req.Payload.SupportedDomains)
	}
	// Bindings sorted by (TargetRef, ExternalAccountID): bank:checking-1 before card:sapphire.
	if len(req.Payload.Bindings) != 2 || req.Payload.Bindings[0].TargetRef != "bank:checking-1" || req.Payload.Bindings[1].TargetRef != "card:sapphire" {
		t.Fatalf("bindings not canonically sorted: %+v", req.Payload.Bindings)
	}
	if !slices.Equal(req.Payload.Bindings[0].SupportedDomains, []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions}) {
		t.Fatalf("binding supportedDomains not sorted: %v", req.Payload.Bindings[0].SupportedDomains)
	}
	if *req.Payload.DomainPolicies[DataSourceDomainPrices].MaxStaleDays != stale5 || *req.Payload.DomainPolicies[DataSourceDomainPrices].GlobalAuthorityRank != globalRank {
		t.Fatalf("unexpected domainPolicies: %+v", req.Payload.DomainPolicies)
	}
	if *req.Payload.Bindings[0].MaxStaleDays != stale3 {
		t.Fatalf("unexpected binding maxStaleDays: %+v", req.Payload.Bindings[0].MaxStaleDays)
	}

	// Verify C0 VersionedEnvelope[DataSource] encode/decode round-trip.
	env := VersionedEnvelope[DataSource]{
		SchemaVersion: DataSourceSchemaVersion,
		Revision:      Revision("1"),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    "2026-06-01T12:00:00Z",
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		Payload:       req.Payload,
	}
	encoded, err := EncodeEnvelope(env)
	if err != nil {
		t.Fatalf("EncodeEnvelope[DataSource] failed: %v", err)
	}
	decoded, err := DecodeVersioned[DataSource](encoded, DataSourceSchemaVersion, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned[DataSource] failed: %v", err)
	}
	if decoded.Payload.ID != "chase-agg" || len(decoded.Payload.Bindings) != 2 {
		t.Fatalf("unexpected decoded DataSource: %+v", decoded.Payload)
	}

	// Verify Get/List/Archive request unmarshaling & validation.
	var getReq GetDataSourceRequest
	if err := json.Unmarshal([]byte(`{"id":"chase-agg","asOf":"2026-06-15"}`), &getReq); err != nil {
		t.Fatalf("GetDataSourceRequest unmarshal failed: %v", err)
	}
	var listReq ListDataSourcesRequest
	if err := json.Unmarshal([]byte(`{"targetRef":"bank:checking-1","domain":"transactions","kind":"aggregator","includeArchived":true}`), &listReq); err != nil {
		t.Fatalf("ListDataSourcesRequest unmarshal failed: %v", err)
	}
	var archReq ArchiveDataSourceRequest
	if err := json.Unmarshal([]byte(`{"id":"chase-agg","effectiveAt":"2026-06-30","expectedRevision":"1"}`), &archReq); err != nil {
		t.Fatalf("ArchiveDataSourceRequest unmarshal failed: %v", err)
	}
}

func TestDataSourceTypesValidationErrorsAndSecretRejection(t *testing.T) {
	t.Parallel()

	badJSONCases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{
			name:    "unknown field rejected",
			raw:     `{"id":"s1","name":"S1","kind":"manual","supportedDomains":["balances"],"valuationPolicy":"observed","apiKey":"nope"}`,
			wantPtr: "/apiKey",
		},
		{
			name:    "null supportedDomains element rejected",
			raw:     `{"id":"s1","name":"S1","kind":"manual","supportedDomains":["balances",null],"valuationPolicy":"observed"}`,
			wantPtr: "/supportedDomains/1",
		},
		{
			name:    "duplicate domainAuthority map key rejected",
			raw:     `{"id":"s1","name":"S1","kind":"manual","supportedDomains":["balances"],"valuationPolicy":"observed","bindings":[{"targetRef":"account:v1","externalAccountId":"e1","supportedDomains":["balances"],"domainAuthority":{"balances":10,"balances":20}}]}`,
			wantPtr: "/bindings/0/domainAuthority/balances",
		},
		{
			name:    "prices forbidden inside account binding",
			raw:     `{"id":"s1","name":"S1","kind":"market_feed","supportedDomains":["prices"],"valuationPolicy":"observed","bindings":[{"targetRef":"account:v1","externalAccountId":"e1","supportedDomains":["prices"],"domainAuthority":{"prices":10}}]}`,
			wantPtr: "/bindings/0/supportedDomains/0",
		},
		{
			name:    "globalAuthorityRank forbidden on non-global domain",
			raw:     `{"id":"s1","name":"S1","kind":"aggregator","supportedDomains":["balances"],"valuationPolicy":"observed","domainPolicies":{"balances":{"globalAuthorityRank":10}}}`,
			wantPtr: "/domainPolicies/balances/globalAuthorityRank",
		},
		{
			name:    "bankAccountKind required for bank binding",
			raw:     `{"id":"s1","name":"S1","kind":"aggregator","supportedDomains":["balances"],"valuationPolicy":"observed","bindings":[{"targetRef":"bank:checking-1","externalAccountId":"e1","supportedDomains":["balances"],"domainAuthority":{"balances":10}}]}`,
			wantPtr: "/bindings/0/bankAccountKind",
		},
		{
			name:    "bankAccountKind forbidden for non-bank binding",
			raw:     `{"id":"s1","name":"S1","kind":"aggregator","supportedDomains":["balances"],"valuationPolicy":"observed","bindings":[{"targetRef":"account:v1","externalAccountId":"e1","bankAccountKind":"deposit","supportedDomains":["balances"],"domainAuthority":{"balances":10}}]}`,
			wantPtr: "/bindings/0/bankAccountKind",
		},
		{
			name:    "authority rank out of range",
			raw:     `{"id":"s1","name":"S1","kind":"aggregator","supportedDomains":["balances"],"valuationPolicy":"observed","bindings":[{"targetRef":"account:v1","externalAccountId":"e1","supportedDomains":["balances"],"domainAuthority":{"balances":1001}}]}`,
			wantPtr: "/bindings/0/domainAuthority/balances",
		},
		{
			name:    "duplicate targetRef within DataSource",
			raw:     `{"id":"s1","name":"S1","kind":"aggregator","supportedDomains":["balances"],"valuationPolicy":"observed","bindings":[{"targetRef":"account:v1","externalAccountId":"e1","supportedDomains":["balances"],"domainAuthority":{"balances":10}},{"targetRef":"account:v1","externalAccountId":"e2","supportedDomains":["balances"],"domainAuthority":{"balances":20}}]}`,
			wantPtr: "/bindings/1/targetRef",
		},
		{
			name:    "duplicate externalAccountId within DataSource",
			raw:     `{"id":"s1","name":"S1","kind":"aggregator","supportedDomains":["balances"],"valuationPolicy":"observed","bindings":[{"targetRef":"account:v1","externalAccountId":"e1","supportedDomains":["balances"],"domainAuthority":{"balances":10}},{"targetRef":"account:v2","externalAccountId":"e1","supportedDomains":["balances"],"domainAuthority":{"balances":20}}]}`,
			wantPtr: "/bindings/1/externalAccountId",
		},
		{
			name:    "credential URL in notes rejected without echo",
			raw:     `{"id":"s1","name":"S1","kind":"aggregator","supportedDomains":["balances"],"valuationPolicy":"observed","notes":"https://u:` + `SecretBridge99` + `@beta-bridge.simplefin.org/simplefin"}`,
			wantPtr: "/notes",
		},
	}

	for _, tc := range badJSONCases {
		t.Run(tc.name, func(t *testing.T) {
			var ds DataSource
			err := json.Unmarshal([]byte(tc.raw), &ds)
			assertDataSourceInvalidPointer(t, err, tc.wantPtr)
			if strings.Contains(err.Error(), "SecretBridge99") {
				t.Fatalf("error echoed secret: %v", err)
			}
		})
	}
}

func TestDataSourceTypesSyncCoverageAndAssessContracts(t *testing.T) {
	t.Parallel()

	// Scoped SyncCoverage with unordered coveredWindows & gaps sorts canonically.
	covRaw := `{
		"id": "chase-agg|transactions|bank:checking-1",
		"sourceId": "chase-agg",
		"domain": "transactions",
		"targetRef": "bank:checking-1",
		"status": "complete",
		"coveredFrom": "2026-01-01",
		"coveredThrough": "2026-06-30",
		"coveredWindows": [
			{"from": "2026-05-01", "through": "2026-06-30"},
			{"from": "2026-01-01", "through": "2026-03-31"}
		],
		"gaps": [
			{"from": "2026-04-01", "through": "2026-04-30", "reason": "missing_window"}
		],
		"lastSyncedAt": "2026-06-30T15:00:00Z",
		"lastSuccessfulSyncAt": "2026-06-30T15:00:00Z",
		"newRecordCount": 14,
		"unchangedRecordCount": 3
	}`
	var cov SyncCoverage
	if err := json.Unmarshal([]byte(covRaw), &cov); err != nil {
		t.Fatalf("SyncCoverage unmarshal failed: %v", err)
	}
	if cov.CoveredWindows[0].From != "2026-01-01" || cov.CoveredWindows[1].From != "2026-05-01" {
		t.Fatalf("coveredWindows not sorted canonically: %+v", cov.CoveredWindows)
	}

	// Global SyncCoverage (empty TargetRef) omits targetRef cleanly on marshal.
	globalCov := SyncCoverage{
		ID:                   "market-feed|prices|*",
		SourceID:             "market-feed",
		Domain:               DataSourceDomainPrices,
		Status:               SyncCoverageStatusNoActivity,
		LastSyncedAt:         "2026-06-30T20:00:00Z",
		LastSuccessfulSyncAt: "2026-06-30T20:00:00Z",
		NewRecordCount:       0,
	}
	wireGlobal, err := json.Marshal(globalCov)
	if err != nil {
		t.Fatalf("marshal global SyncCoverage failed: %v", err)
	}
	if strings.Contains(string(wireGlobal), "targetRef") {
		t.Fatalf("expected empty targetRef omitted from JSON, got %s", wireGlobal)
	}
	var roundTripGlobal SyncCoverage
	if err := json.Unmarshal(wireGlobal, &roundTripGlobal); err != nil {
		t.Fatalf("unmarshal global SyncCoverage failed: %v", err)
	}

	// C0 VersionedEnvelope[SyncCoverage] parity.
	env := VersionedEnvelope[SyncCoverage]{
		SchemaVersion: SyncCoverageSchemaVersion,
		Revision:      Revision("1"),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2026-06-30",
		RecordedAt:    "2026-06-30T15:00:00Z",
		Payload:       cov,
	}
	enc, err := EncodeEnvelope(env)
	if err != nil {
		t.Fatalf("EncodeEnvelope[SyncCoverage] failed: %v", err)
	}
	if _, err := DecodeVersioned[SyncCoverage](enc, SyncCoverageSchemaVersion, nil); err != nil {
		t.Fatalf("DecodeVersioned[SyncCoverage] failed: %v", err)
	}

	// RecordSyncCoverageRequest validation boundaries.
	var recReq RecordSyncCoverageRequest
	assertDataSourceInvalidPointer(t, json.Unmarshal([]byte(`{"sourceId":"s1","domain":"transactions","status":"no_activity","lastSyncedAt":"2026-06-30T00:00:00Z","newRecordCount":1}`), &recReq), "/newRecordCount")
	assertDataSourceInvalidPointer(t, json.Unmarshal([]byte(`{"sourceId":"s1","domain":"transactions","status":"partial_failure","lastSyncedAt":"2026-06-30T00:00:00Z"}`), &recReq), "/errorCode")
	secretErr := json.Unmarshal([]byte(`{"sourceId":"s1","domain":"transactions","status":"partial_failure","lastSyncedAt":"2026-06-30T00:00:00Z","errorCode":"AUTH_ERR","resumeCursor":"access_token=SuperSecretCursor88"}`), &recReq)
	assertDataSourceInvalidPointer(t, secretErr, "/resumeCursor")
	if strings.Contains(secretErr.Error(), "SuperSecretCursor88") {
		t.Fatalf("resumeCursor error echoed secret: %v", secretErr)
	}

	// AssessSourceCoverageRequest canonical filter sorting & deduplication.
	var assessReq AssessSourceCoverageRequest
	if err := json.Unmarshal([]byte(`{
		"asOf": "2026-06-30",
		"windowFrom": "2026-01-01",
		"windowThrough": "2026-06-30",
		"sourceIds": ["z-src", "a-src", "z-src"],
		"targetRefs": ["card:c1", "bank:b1", "card:c1"],
		"domains": ["transactions", "balances", "transactions"],
		"includeUnboundTargets": true
	}`), &assessReq); err != nil {
		t.Fatalf("AssessSourceCoverageRequest unmarshal failed: %v", err)
	}
	if !slices.Equal(assessReq.SourceIDs, []string{"a-src", "z-src"}) {
		t.Fatalf("sourceIds not canonical: %v", assessReq.SourceIDs)
	}
	if !slices.Equal(assessReq.TargetRefs, []SourceTargetRef{"bank:b1", "card:c1"}) {
		t.Fatalf("targetRefs not canonical: %v", assessReq.TargetRefs)
	}
	if !slices.Equal(assessReq.Domains, []DataSourceDomain{DataSourceDomainBalances, DataSourceDomainTransactions}) {
		t.Fatalf("domains not canonical: %v", assessReq.Domains)
	}
	var badAssess AssessSourceCoverageRequest
	assertDataSourceInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":"2026-06-30","windowFrom":"2026-06-30","windowThrough":"2026-06-01"}`), &badAssess), "/windowThrough")
}

func TestDataSourceTypesSourceRecordConflictAndIngestBatch(t *testing.T) {
	t.Parallel()

	digest := strings.Repeat("a", 64)
	recRaw := `{
		"id": "chase-agg|transactions|ext-post-1",
		"sourceId": "chase-agg",
		"externalRecordId": "ext-post-1",
		"targetRef": "bank:checking-1",
		"domain": "transactions",
		"lifecycleState": "posted",
		"replacesPendingExternalId": "ext-pend-1",
		"effectiveDate": "2026-06-03",
		"authorizedDate": "2026-06-01",
		"observedAt": "2026-06-03T14:00:00Z",
		"importedAt": "2026-06-03T14:01:00Z",
		"valuationPolicy": "observed",
		"authorityRank": 20,
		"amount": {"currency": "USD", "amount": "-61.25"},
		"canonicalRecordRef": "bank-posting:norm/abc123",
		"payloadDigest": "` + digest + `",
		"fieldProvenance": {
			"/amount": {
				"sourceId": "chase-agg",
				"externalRecordId": "ext-post-1",
				"observedAt": "2026-06-03T14:00:00Z",
				"effectiveDate": "2026-06-03",
				"valuationPolicy": "observed",
				"authorityRank": 20
			}
		}
	}`
	var rec SourceRecord
	if err := json.Unmarshal([]byte(recRaw), &rec); err != nil {
		t.Fatalf("SourceRecord unmarshal failed: %v", err)
	}
	if rec.Amount == nil || rec.Amount.Cents() != -6125 {
		t.Fatalf("unexpected SourceRecord amount: %+v", rec.Amount)
	}

	// C0 VersionedEnvelope[SourceRecord] round-trip.
	env := VersionedEnvelope[SourceRecord]{
		SchemaVersion: SourceRecordSchemaVersion,
		Revision:      Revision("1"),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2026-06-03",
		RecordedAt:    "2026-06-03T14:01:00Z",
		Payload:       rec,
	}
	enc, err := EncodeEnvelope(env)
	if err != nil {
		t.Fatalf("EncodeEnvelope[SourceRecord] failed: %v", err)
	}
	if _, err := DecodeVersioned[SourceRecord](enc, SourceRecordSchemaVersion, nil); err != nil {
		t.Fatalf("DecodeVersioned[SourceRecord] failed: %v", err)
	}

	// All 7 C11-compatible IngestItemConflict codes validate cleanly.
	for _, code := range []string{
		IngestConflictMutatedPostedRecord,
		IngestConflictAuthorityConflict,
		IngestConflictAuthorityOverrideReq,
		IngestConflictInvalidPendingTransition,
		IngestConflictReconciliationMismatch,
		IngestConflictDuplicateExternalIDBatch,
		IngestConflictArithmeticContradiction,
	} {
		conflict := IngestItemConflict{
			Code:                  code,
			FieldPath:             "/balance",
			ExistingSourceID:      "broker-csv",
			ExistingAuthorityRank: 10,
			ExistingValue:         "10450.25",
			ExistingObservedAt:    "2026-06-30T12:00:00Z",
			IncomingSourceID:      "agg-feed",
			IncomingAuthorityRank: 20,
			IncomingValue:         "10449.80",
			IncomingObservedAt:    "2026-06-30T18:00:00Z",
			ResolutionHint:        "Review authoritative broker statement before overriding.",
		}
		rawC, err := json.Marshal(conflict)
		if err != nil {
			t.Fatalf("marshal conflict %q failed: %v", code, err)
		}
		var decC IngestItemConflict
		if err := json.Unmarshal(rawC, &decC); err != nil {
			t.Fatalf("unmarshal conflict %q failed: %v", code, err)
		}
	}

	// Full IngestNormalizedBatchRequest covering all 8 normalized item types + coverageUpdate.
	batchRaw := `{
		"sourceId": "multi-adapter",
		"dryRun": true,
		"conflictPolicy": "fail_closed",
		"importedAt": "2026-06-30T16:00:00Z",
		"effectiveAt": "2026-06-30",
		"bankTransactions": [{
			"externalRecordId": "tx-1",
			"targetRef": "bank:checking-1",
			"status": "pending",
			"effectiveDate": "2026-06-29",
			"authorizedDate": "2026-06-29",
			"amount": {"currency": "USD", "amount": "-50.00"},
			"payee": "Corner Bistro",
			"memo": "Dinner auth",
			"observedAt": "2026-06-29T19:30:00Z"
		}],
		"bankBalances": [{
			"externalRecordId": "bal-1",
			"targetRef": "bank:checking-1",
			"effectiveDate": "2026-06-30",
			"balance": {"currency": "USD", "amount": "2000.00"},
			"observedAt": "2026-06-30T15:00:00Z"
		}],
		"cardStatements": [{
			"externalRecordId": "stmt-1",
			"targetRef": "card:sapphire",
			"statementCloseDate": "2026-06-25",
			"paymentDate": "2026-07-20",
			"statementBalance": {"currency": "USD", "amount": "0.00"},
			"observedAt": "2026-06-26T08:00:00Z"
		}],
		"brokerageActivities": [{
			"externalRecordId": "trade-1",
			"targetRef": "account:vanguard-taxable",
			"status": "posted",
			"kind": "buy",
			"effectiveDate": "2026-06-28",
			"symbol": "VTI",
			"shares": 10.5,
			"price": {"currency": "USD", "amount": "275.00"},
			"commission": {"currency": "USD", "amount": "0.00"},
			"observedAt": "2026-06-28T20:00:00Z"
		}],
		"accountValuations": [{
			"externalRecordId": "val-1",
			"targetRef": "account:vanguard-taxable",
			"effectiveDate": "2026-06-30",
			"balance": {"currency": "USD", "amount": "0.00"},
			"observedAt": "2026-06-30T21:00:00Z"
		}],
		"quotes": [{
			"externalRecordId": "q-vti-2026-06-30",
			"symbol": "VTI",
			"price": {"currency": "USD", "amount": "276.45"},
			"asOf": "2026-06-30T20:00:00Z",
			"observedAt": "2026-06-30T20:05:00Z"
		}],
		"liabilityBalances": [{
			"externalRecordId": "loan-bal-1",
			"targetRef": "loan:mortgage-1",
			"effectiveDate": "2026-06-30",
			"remainingBalance": {"currency": "USD", "amount": "325000.00"},
			"escrowBalance": {"currency": "USD", "amount": "4200.50"},
			"observedAt": "2026-06-30T15:00:00Z"
		}],
		"payrollObservations": [{
			"externalRecordId": "pay-2026-06-30",
			"targetRef": "entity:alex",
			"effectiveDate": "2026-06-30",
			"employer": "Acme Corp",
			"grossPay": {"currency": "USD", "amount": "5000.00"},
			"netPay": {"currency": "USD", "amount": "2500.00"},
			"federalTaxWithheld": {"currency": "USD", "amount": "1200.00"},
			"stateTaxWithheld": {"currency": "USD", "amount": "400.00"},
			"socialSecurityTax": {"currency": "USD", "amount": "310.00"},
			"medicareTax": {"currency": "USD", "amount": "72.50"},
			"preTaxRetirement": {"currency": "USD", "amount": "517.50"},
			"observedAt": "2026-06-30T12:00:00Z"
		}],
		"coverageUpdate": {
			"sourceId": "multi-adapter",
			"domain": "transactions",
			"targetRef": "bank:checking-1",
			"status": "complete",
			"coveredFrom": "2026-06-01",
			"coveredThrough": "2026-06-30",
			"lastSyncedAt": "2026-06-30T16:00:00Z",
			"newRecordCount": 1
		}
	}`
	var batch IngestNormalizedBatchRequest
	if err := json.Unmarshal([]byte(batchRaw), &batch); err != nil {
		t.Fatalf("IngestNormalizedBatchRequest unmarshal failed: %v", err)
	}
	if batch.ItemCount() != 8 {
		t.Fatalf("ItemCount() = %d, want 8", batch.ItemCount())
	}
	if batch.CardStatements[0].StatementBalance.Cents() != 0 {
		t.Fatalf("expected explicit $0.00 card statement balance preserved")
	}
	if batch.AccountValuations[0].Balance.Cents() != 0 {
		t.Fatalf("expected explicit $0.00 account valuation balance preserved")
	}

	// Reject coverageUpdate.sourceId mismatch.
	var mismatch IngestNormalizedBatchRequest
	assertDataSourceInvalidPointer(t, json.Unmarshal([]byte(`{
		"sourceId": "src-a",
		"coverageUpdate": {
			"sourceId": "src-b",
			"domain": "prices",
			"status": "no_activity",
			"lastSyncedAt": "2026-06-30T16:00:00Z"
		}
	}`), &mismatch), "/coverageUpdate/sourceId")

	// Reject empty batch.
	if err := (IngestNormalizedBatchRequest{SourceID: "src-a"}).Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty batch, got %v", err)
	}

	// Reject > 2,000 items.
	overCap := IngestNormalizedBatchRequest{
		SourceID:     "src-a",
		BankBalances: make([]NormalizedBankBalance, IngestNormalizedBatchMaxItems+1),
	}
	if err := overCap.Validate(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for >2000 items, got %v", err)
	}
}

func TestSourceRecordPayrollBreakdownValidationAndCompat(t *testing.T) {
	t.Parallel()

	digest := strings.Repeat("b", 64)
	basePayrollRecord := func(amountCents int64, breakdown *PayrollSourceBreakdown) SourceRecord {
		amt := USDFromCents(amountCents)
		return SourceRecord{
			ID:               "adp-payroll|payroll|pay-2026-06-05",
			SourceID:         "adp-payroll",
			ExternalRecordID: "pay-2026-06-05",
			TargetRef:        "entity:alex",
			Domain:           DataSourceDomainPayroll,
			LifecycleState:   SourceRecordStatePosted,
			EffectiveDate:    "2026-06-05",
			ObservedAt:       "2026-06-05T12:00:00Z",
			ImportedAt:       "2026-06-05T12:01:00Z",
			ValuationPolicy:  ValuationPolicyObserved,
			AuthorityRank:    10,
			Amount:           &amt,
			PayloadDigest:    digest,
			PayrollBreakdown: breakdown,
		}
	}

	// 1. Legacy payroll SourceRecord without PayrollBreakdown decodes, validates,
	// and omits "payrollBreakdown" from JSON identically.
	legacyJSON := `{
		"id": "adp-payroll|payroll|pay-legacy-1",
		"sourceId": "adp-payroll",
		"externalRecordId": "pay-legacy-1",
		"targetRef": "entity:alex",
		"domain": "payroll",
		"lifecycleState": "posted",
		"effectiveDate": "2026-06-05",
		"observedAt": "2026-06-05T12:00:00Z",
		"importedAt": "2026-06-05T12:01:00Z",
		"valuationPolicy": "observed",
		"authorityRank": 10,
		"amount": {"currency": "USD", "amount": "3215.48"},
		"payloadDigest": "` + digest + `"
	}`
	var legacy SourceRecord
	if err := json.Unmarshal([]byte(legacyJSON), &legacy); err != nil {
		t.Fatalf("legacy payroll SourceRecord unmarshal failed: %v", err)
	}
	if legacy.PayrollBreakdown != nil {
		t.Fatalf("expected nil PayrollBreakdown on legacy record, got %+v", legacy.PayrollBreakdown)
	}
	legacyRaw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("legacy payroll SourceRecord marshal failed: %v", err)
	}
	if strings.Contains(string(legacyRaw), "payrollBreakdown") {
		t.Fatalf("legacy record unexpectedly serialized payrollBreakdown: %s", legacyRaw)
	}

	// 2. Valid itemized PayrollBreakdown (Case 1 exact cents with preTaxRetirement,
	// rothRetirement, and hsaContribution) trims employer, clones pointers, and
	// round-trips inside C0 VersionedEnvelope[SourceRecord] at schemaVersion=1.
	fed := USDFromCents(55_000)
	state := USDFromCents(20_000)
	ss := USDFromCents(31_000)
	med := USDFromCents(7_250)
	preTax := USDFromCents(40_000)
	roth := USDFromCents(10_000)
	hsa := USDFromCents(10_000)
	health := USDFromCents(5_202)
	itemized := basePayrollRecord(321_548, &PayrollSourceBreakdown{
		Employer:           "  Acme Corp  ",
		GrossPay:           USDFromCents(500_000),
		NetPay:             USDFromCents(321_548),
		FederalTaxWithheld: &fed,
		StateTaxWithheld:   &state,
		SocialSecurityTax:  &ss,
		MedicareTax:        &med,
		PreTaxRetirement:   &preTax,
		RothRetirement:     &roth,
		HSAContribution:    &hsa,
		HealthInsurance:    &health,
	})
	canon, err := itemized.Canonical()
	if err != nil {
		t.Fatalf("itemized SourceRecord.Canonical() failed: %v", err)
	}
	if canon.PayrollBreakdown == nil || canon.PayrollBreakdown.Employer != "Acme Corp" {
		t.Fatalf("expected trimmed employer, got %+v", canon.PayrollBreakdown)
	}
	// Mutating original pointer must not mutate canonical copy.
	preTax = USDFromCents(99_999)
	if canon.PayrollBreakdown.PreTaxRetirement.Cents() != 40_000 {
		t.Fatalf("Canonical() did not deep-clone PreTaxRetirement pointer")
	}

	env := VersionedEnvelope[SourceRecord]{
		SchemaVersion: SourceRecordSchemaVersion,
		Revision:      Revision("1"),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2026-06-05",
		RecordedAt:    "2026-06-05T12:01:00Z",
		Payload:       canon,
	}
	enc, err := EncodeEnvelope(env)
	if err != nil {
		t.Fatalf("EncodeEnvelope[SourceRecord] failed: %v", err)
	}
	decEnv, err := DecodeVersioned[SourceRecord](enc, SourceRecordSchemaVersion, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned[SourceRecord] failed: %v", err)
	}
	gotPB := decEnv.Payload.PayrollBreakdown
	if gotPB == nil ||
		gotPB.GrossPay.Cents() != 500_000 ||
		gotPB.NetPay.Cents() != 321_548 ||
		gotPB.PreTaxRetirement == nil || gotPB.PreTaxRetirement.Cents() != 40_000 ||
		gotPB.RothRetirement == nil || gotPB.RothRetirement.Cents() != 10_000 ||
		gotPB.HSAContribution == nil || gotPB.HSAContribution.Cents() != 10_000 ||
		gotPB.OtherDeductions != nil {
		t.Fatalf("unexpected round-tripped PayrollBreakdown: %+v", gotPB)
	}

	// 3. Valid non-itemized PayrollBreakdown (netPay <= grossPay).
	nonItemized := basePayrollRecord(321_548, &PayrollSourceBreakdown{
		Employer: "Acme Corp",
		GrossPay: USDFromCents(500_000),
		NetPay:   USDFromCents(321_548),
	})
	if err := nonItemized.Validate(); err != nil {
		t.Fatalf("non-itemized PayrollBreakdown failed validation: %v", err)
	}

	// 4. Validation rejections with exact RFC 6901 JSON Pointers.
	nonPayroll := basePayrollRecord(321_548, &PayrollSourceBreakdown{
		Employer: "Acme Corp",
		GrossPay: USDFromCents(500_000),
		NetPay:   USDFromCents(321_548),
	})
	nonPayroll.Domain = DataSourceDomainTransactions
	nonPayroll.ID = "adp-payroll|transactions|pay-2026-06-05"
	assertDataSourceInvalidPointer(t, nonPayroll.Validate(), "/payrollBreakdown")

	noAmt := basePayrollRecord(321_548, &PayrollSourceBreakdown{
		Employer: "Acme Corp",
		GrossPay: USDFromCents(500_000),
		NetPay:   USDFromCents(321_548),
	})
	noAmt.Amount = nil
	assertDataSourceInvalidPointer(t, noAmt.Validate(), "/payrollBreakdown/netPay")

	mismatchAmt := basePayrollRecord(321_549, &PayrollSourceBreakdown{
		Employer: "Acme Corp",
		GrossPay: USDFromCents(500_000),
		NetPay:   USDFromCents(321_548),
	})
	assertDataSourceInvalidPointer(t, mismatchAmt.Validate(), "/payrollBreakdown/netPay")

	negGross := basePayrollRecord(0, &PayrollSourceBreakdown{
		Employer: "Acme Corp",
		GrossPay: USDFromCents(-1),
		NetPay:   USDFromCents(0),
	})
	assertDataSourceInvalidPointer(t, negGross.Validate(), "/payrollBreakdown/grossPay")

	negNet := basePayrollRecord(-1, &PayrollSourceBreakdown{
		Employer: "Acme Corp",
		GrossPay: USDFromCents(100),
		NetPay:   USDFromCents(-1),
	})
	assertDataSourceInvalidPointer(t, negNet.Validate(), "/payrollBreakdown/netPay")

	negDed := USDFromCents(-100)
	negRet := basePayrollRecord(500_100, &PayrollSourceBreakdown{
		Employer:         "Acme Corp",
		GrossPay:         USDFromCents(500_000),
		NetPay:           USDFromCents(500_100),
		PreTaxRetirement: &negDed,
	})
	assertDataSourceInvalidPointer(t, negRet.Validate(), "/payrollBreakdown/preTaxRetirement")

	ded2500 := USDFromCents(250_000)
	offByCentHigh := basePayrollRecord(250_001, &PayrollSourceBreakdown{
		Employer:           "Acme Corp",
		GrossPay:           USDFromCents(500_000),
		NetPay:             USDFromCents(250_001),
		FederalTaxWithheld: &ded2500,
	})
	assertDataSourceInvalidPointer(t, offByCentHigh.Validate(), "/payrollBreakdown/netPay")

	offByCentLow := basePayrollRecord(249_999, &PayrollSourceBreakdown{
		Employer:           "Acme Corp",
		GrossPay:           USDFromCents(500_000),
		NetPay:             USDFromCents(249_999),
		FederalTaxWithheld: &ded2500,
	})
	assertDataSourceInvalidPointer(t, offByCentLow.Validate(), "/payrollBreakdown/netPay")

	netOverGross := basePayrollRecord(500_001, &PayrollSourceBreakdown{
		Employer: "Acme Corp",
		GrossPay: USDFromCents(500_000),
		NetPay:   USDFromCents(500_001),
	})
	assertDataSourceInvalidPointer(t, netOverGross.Validate(), "/payrollBreakdown/netPay")

	secretEmployer := "https://alice:supersecret@payroll.example.com"
	badSecret := basePayrollRecord(321_548, &PayrollSourceBreakdown{
		Employer: secretEmployer,
		GrossPay: USDFromCents(500_000),
		NetPay:   USDFromCents(321_548),
	})
	secretErr := badSecret.Validate()
	assertDataSourceInvalidPointer(t, secretErr, "/payrollBreakdown/employer")
	if strings.Contains(secretErr.Error(), "supersecret") {
		t.Fatalf("employer secret leaked in error: %v", secretErr)
	}

	// 5. Strict contractjson rejection on PayrollSourceBreakdown.
	var pb PayrollSourceBreakdown
	assertDataSourceInvalidPointer(t, json.Unmarshal([]byte(`{"employer":"Acme","grossPay":{"currency":"USD","amount":"100.00"},"netPay":{"currency":"USD","amount":"100.00"},"extra":1}`), &pb), "/extra")
	assertDataSourceInvalidPointer(t, json.Unmarshal([]byte(`{"employer":"Acme","grossPay":{"currency":"USD","amount":"100.00"},"netPay":{"currency":"USD","amount":"100.00"},"hsaContribution":null}`), &pb), "/hsaContribution")
	var recNull SourceRecord
	assertDataSourceInvalidPointer(t, json.Unmarshal([]byte(`{
		"id": "adp-payroll|payroll|pay-null",
		"sourceId": "adp-payroll",
		"externalRecordId": "pay-null",
		"targetRef": "entity:alex",
		"domain": "payroll",
		"lifecycleState": "posted",
		"effectiveDate": "2026-06-05",
		"observedAt": "2026-06-05T12:00:00Z",
		"importedAt": "2026-06-05T12:01:00Z",
		"valuationPolicy": "observed",
		"authorityRank": 10,
		"amount": {"currency": "USD", "amount": "3215.48"},
		"payloadDigest": "`+digest+`",
		"payrollBreakdown": null
	}`), &recNull), "/payrollBreakdown")
}
