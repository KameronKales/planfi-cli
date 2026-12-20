package planning

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeDataSourceStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[DataSource], error) {
	var zero VersionedEnvelope[DataSource]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored data source: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored data source revision")
	}
	env, err := DecodeVersioned[DataSource]([]byte(stored.Envelope), DataSourceSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored data source revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeDataSourceCurrentRecord(env VersionedEnvelope[DataSource], rev int64) ([]byte, json.RawMessage, error) {
	payloadRaw, err := json.Marshal(env.Payload)
	if err != nil {
		return nil, nil, err
	}
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: env.SchemaVersion,
		Revision:      env.Revision.String(),
		Status:        storage.EnvelopeStatus(env.Status),
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       json.RawMessage(payloadRaw),
	})
	if err != nil {
		return nil, nil, err
	}
	currentBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		return nil, nil, err
	}
	return currentBytes, json.RawMessage(payloadRaw), nil
}

// loadActiveDataSourceTx reads the current active DataSource envelope for id
// from v1/datasource inside an existing read or write transaction. It returns
// ErrNotFound when absent or tombstoned, and fails closed with
// ErrUnsupportedSchemaVersion when the stored schemaVersion exceeds
// DataSourceSchemaVersion.
func loadActiveDataSourceTx(tx household.Reader, id string) (int64, VersionedEnvelope[DataSource], error) {
	var zero VersionedEnvelope[DataSource]
	if tx == nil {
		return 0, zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateDataSourceID(id); err != nil {
		return 0, zero, contractjson.At("id", err)
	}
	raw, err := tx.Get(household.Key{Collection: dataSourceCollection, Parts: []string{id}})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("data source %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeDataSourceStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("data source %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored data source payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored data source payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

// listActiveDataSourcesTx reads all active DataSource envelopes from
// v1/datasource inside an existing single-snapshot read or write transaction,
// sorted ascending by DataSource.ID. Stored rows with schemaVersion >
// DataSourceSchemaVersion fail closed with ErrUnsupportedSchemaVersion.
func listActiveDataSourcesTx(tx household.Reader) ([]VersionedEnvelope[DataSource], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := tx.Scan(dataSourceCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[DataSource], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeDataSourceStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored data source payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored data source payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[DataSource]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

// listAllDataSourcesTx returns all active DataSource envelopes plus the latest
// tombstoned revision for any archived DataSource ID not currently active,
// sorted ascending by DataSource.ID.
func listAllDataSourcesTx(tx household.Reader) ([]VersionedEnvelope[DataSource], error) {
	active, err := listActiveDataSourcesTx(tx)
	if err != nil {
		return nil, err
	}
	activeIDs := make(map[string]struct{}, len(active))
	for _, env := range active {
		activeIDs[env.Payload.ID] = struct{}{}
	}

	revRows, err := tx.Scan(dataSourceRevisionCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	type latestRecord struct {
		rev int64
		env VersionedEnvelope[DataSource]
	}
	archivedLatest := make(map[string]latestRecord)
	for _, row := range revRows {
		if len(row.Parts) != 2 {
			return nil, fmt.Errorf("invalid stored data source revision key %v", row.Parts)
		}
		rev, env, err := decodeDataSourceStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		id := row.Parts[0]
		if env.Payload.ID != id {
			return nil, fmt.Errorf("stored data source revision payload id %q does not match key %q", env.Payload.ID, id)
		}
		if _, isActive := activeIDs[id]; isActive {
			continue
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored data source revision payload: %w", err)
		}
		env.Payload = canon
		if prev, ok := archivedLatest[id]; !ok || rev > prev.rev {
			archivedLatest[id] = latestRecord{rev: rev, env: env}
		}
	}

	out := make([]VersionedEnvelope[DataSource], 0, len(active)+len(archivedLatest))
	out = append(out, active...)
	for id, rec := range archivedLatest {
		if rec.env.Status != EnvelopeStatusTombstoned {
			return nil, fmt.Errorf("stored data source %q latest revision %d has status %q without active current row", id, rec.rev, rec.env.Status)
		}
		out = append(out, rec.env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[DataSource]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readDataSourceAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[DataSource], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateDataSourceID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[DataSource](
		tx,
		dataSourceRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		DataSourceSchemaVersion,
		nil,
	)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	env := fromStorageEnvelope(storedEnv)
	if env.Payload.ID != id {
		return nil, false, fmt.Errorf("stored data source payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored data source payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

// resolvedBindingAuthority captures the effective authority rank, valuation
// policy, and freshness threshold resolved for one active (sourceId, domain,
// targetRef) tuple inside a transaction.
type resolvedBindingAuthority struct {
	Source          VersionedEnvelope[DataSource]
	Binding         *AccountSourceBinding
	Domain          DataSourceDomain
	TargetRef       SourceTargetRef
	AuthorityRank   int
	HasExplicitRank bool
	ValuationPolicy ValuationPolicy
	MaxStaleDays    int
}

func effectiveDataSourceMaxStaleDays(ds DataSource, binding *AccountSourceBinding, domain DataSourceDomain) int {
	if binding != nil && binding.MaxStaleDays != nil {
		return *binding.MaxStaleDays
	}
	if pol, ok := ds.DomainPolicies[domain]; ok && pol.MaxStaleDays != nil {
		return *pol.MaxStaleDays
	}
	if ds.DefaultMaxStaleDays > 0 {
		return ds.DefaultMaxStaleDays
	}
	return domain.DefaultMaxStaleDays()
}

func effectiveDataSourceValuationPolicy(ds DataSource, binding *AccountSourceBinding, domain DataSourceDomain) ValuationPolicy {
	if binding != nil && binding.ValuationPolicy != "" {
		return binding.ValuationPolicy
	}
	if pol, ok := ds.DomainPolicies[domain]; ok && pol.ValuationPolicy != "" {
		return pol.ValuationPolicy
	}
	return ds.ValuationPolicy
}

func cloneAccountSourceBinding(b AccountSourceBinding) AccountSourceBinding {
	out := b
	out.SupportedDomains = slices.Clone(b.SupportedDomains)
	if len(b.DomainAuthority) > 0 {
		out.DomainAuthority = make(map[DataSourceDomain]int, len(b.DomainAuthority))
		for k, v := range b.DomainAuthority {
			out.DomainAuthority[k] = v
		}
	}
	out.MaxStaleDays = cloneIntPtr(b.MaxStaleDays)
	return out
}

func resolveBindingAuthorityFromSource(env VersionedEnvelope[DataSource], domain DataSourceDomain, targetRef SourceTargetRef) (resolvedBindingAuthority, error) {
	var zero resolvedBindingAuthority
	ds := env.Payload
	if !domain.IsValid() {
		return zero, contractjson.At("domain", errors.New("domain must be a canonical data source domain"))
	}
	if !slices.Contains(ds.SupportedDomains, domain) {
		return zero, contractjson.At("domain", fmt.Errorf("data source %q does not support domain %q", ds.ID, domain))
	}
	if domain.IsGlobal() {
		if !targetRef.IsEmpty() {
			return zero, contractjson.At("targetRef", fmt.Errorf("targetRef must be omitted for global domain %q", domain))
		}
		rank := DataSourceMaxAuthorityRank
		hasExplicit := false
		if pol, ok := ds.DomainPolicies[domain]; ok && pol.GlobalAuthorityRank != nil {
			rank = *pol.GlobalAuthorityRank
			hasExplicit = true
		}
		return resolvedBindingAuthority{
			Source:          env,
			Binding:         nil,
			Domain:          domain,
			TargetRef:       "",
			AuthorityRank:   rank,
			HasExplicitRank: hasExplicit,
			ValuationPolicy: effectiveDataSourceValuationPolicy(ds, nil, domain),
			MaxStaleDays:    effectiveDataSourceMaxStaleDays(ds, nil, domain),
		}, nil
	}

	if targetRef.IsEmpty() {
		return zero, contractjson.At("targetRef", fmt.Errorf("targetRef is required for non-global domain %q", domain))
	}
	canonRef, err := ParseSourceTargetRef(string(targetRef))
	if err != nil {
		return zero, contractjson.At("targetRef", err)
	}
	for _, b := range ds.Bindings {
		if b.TargetRef != canonRef {
			continue
		}
		rank, ok := b.DomainAuthority[domain]
		if !ok || !slices.Contains(b.SupportedDomains, domain) {
			return zero, contractjson.At("domain", fmt.Errorf("data source %q binding for %q does not support domain %q", ds.ID, canonRef, domain))
		}
		cloned := cloneAccountSourceBinding(b)
		return resolvedBindingAuthority{
			Source:          env,
			Binding:         &cloned,
			Domain:          domain,
			TargetRef:       canonRef,
			AuthorityRank:   rank,
			HasExplicitRank: true,
			ValuationPolicy: effectiveDataSourceValuationPolicy(ds, &cloned, domain),
			MaxStaleDays:    effectiveDataSourceMaxStaleDays(ds, &cloned, domain),
		}, nil
	}
	return zero, contractjson.At("targetRef", fmt.Errorf("data source %q has no active binding for target %q", ds.ID, canonRef))
}

// resolveBindingAuthorityTx loads the active DataSource for sourceID and
// resolves its authoritative binding, rank, valuation policy, and freshness
// threshold for (domain, targetRef) inside an existing transaction.
func resolveBindingAuthorityTx(tx household.Reader, sourceID string, domain DataSourceDomain, targetRef SourceTargetRef) (resolvedBindingAuthority, error) {
	var zero resolvedBindingAuthority
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateDataSourceID(sourceID); err != nil {
		return zero, contractjson.At("sourceId", err)
	}
	if !domain.IsValid() {
		return zero, contractjson.At("domain", errors.New("domain must be a canonical data source domain"))
	}
	_, env, err := loadActiveDataSourceTx(tx, sourceID)
	if err != nil {
		return zero, err
	}
	return resolveBindingAuthorityFromSource(env, domain, targetRef)
}

// listTargetDomainAuthoritiesTx returns all active DataSource authority entries
// covering (domain, targetRef), sorted ascending by (AuthorityRank, SourceID).
func listTargetDomainAuthoritiesTx(tx household.Reader, domain DataSourceDomain, targetRef SourceTargetRef) ([]resolvedBindingAuthority, error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if !domain.IsValid() {
		return nil, contractjson.At("domain", errors.New("domain must be a canonical data source domain"))
	}
	var canonRef SourceTargetRef
	if domain.IsGlobal() {
		if !targetRef.IsEmpty() {
			return nil, contractjson.At("targetRef", fmt.Errorf("targetRef must be omitted for global domain %q", domain))
		}
	} else {
		if targetRef.IsEmpty() {
			return nil, contractjson.At("targetRef", fmt.Errorf("targetRef is required for non-global domain %q", domain))
		}
		var err error
		canonRef, err = ParseSourceTargetRef(string(targetRef))
		if err != nil {
			return nil, contractjson.At("targetRef", err)
		}
	}
	active, err := listActiveDataSourcesTx(tx)
	if err != nil {
		return nil, err
	}
	out := make([]resolvedBindingAuthority, 0)
	for _, env := range active {
		res, err := resolveBindingAuthorityFromSource(env, domain, canonRef)
		if err != nil {
			if errors.Is(err, ErrInvalidInput) {
				continue
			}
			return nil, err
		}
		out = append(out, res)
	}
	slices.SortFunc(out, func(a, b resolvedBindingAuthority) int {
		if c := cmp.Compare(a.AuthorityRank, b.AuthorityRank); c != 0 {
			return c
		}
		return strings.Compare(a.Source.Payload.ID, b.Source.Payload.ID)
	})
	return out, nil
}

type indexedAccountSourceBinding struct {
	origIdx int
	binding AccountSourceBinding
}

func mapBindingsToCallerOrder(rawBindings, canonicalBindings []AccountSourceBinding) []indexedAccountSourceBinding {
	if len(canonicalBindings) == 0 {
		return nil
	}
	origIdxByTarget := make(map[SourceTargetRef]int, len(rawBindings))
	for i, raw := range rawBindings {
		if canonRef, err := ParseSourceTargetRef(string(raw.TargetRef)); err == nil {
			origIdxByTarget[canonRef] = i
		}
	}
	ordered := make([]indexedAccountSourceBinding, 0, len(canonicalBindings))
	for i, cb := range canonicalBindings {
		idx := i
		if orig, ok := origIdxByTarget[cb.TargetRef]; ok {
			idx = orig
		}
		ordered = append(ordered, indexedAccountSourceBinding{
			origIdx: idx,
			binding: cb,
		})
	}
	slices.SortFunc(ordered, func(a, b indexedAccountSourceBinding) int {
		return cmp.Compare(a.origIdx, b.origIdx)
	})
	return ordered
}

func validateDataSourceProvenanceRefsTx(tx household.Reader, actorEntityID, sourceDocID string) error {
	if actorEntityID != "" {
		if _, _, err := readActiveHouseholdEntity(tx, actorEntityID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("actorEntityId", fmt.Errorf("actor entity %q does not exist or is archived", actorEntityID))
			}
			return err
		}
	}
	if sourceDocID != "" {
		if _, _, err := readActiveDocumentRef(tx, sourceDocID); err != nil {
			if errors.Is(err, ErrNotFound) {
				return contractjson.At("sourceDocId", fmt.Errorf("source document %q does not exist or is archived", sourceDocID))
			}
			return err
		}
	}
	return nil
}

func validateDataSourceBindingsTargetsTx(ctx context.Context, tx household.Reader, bindings []indexedAccountSourceBinding) error {
	if len(bindings) == 0 {
		return nil
	}
	var (
		budgetLoaded bool
		budgetPlan   budget.Plan
	)
	ensureBudget := func() error {
		if budgetLoaded {
			return nil
		}
		var err error
		budgetPlan, err = budget.Records(ctx, tx)
		if err != nil {
			return err
		}
		budgetLoaded = true
		return nil
	}

	for _, item := range bindings {
		idx := strconv.Itoa(item.origIdx)
		b := item.binding
		kind, rawID, err := b.TargetRef.Split()
		if err != nil {
			return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", err))))
		}
		if err := ValidateNoCredentialMaterial("", rawID); err != nil {
			return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", err))))
		}

		switch kind {
		case SourceTargetBank:
			if !budget.ValidEnvelopeID(rawID) {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", errors.New("bank target destination must be a valid budget destination slug")))))
			}
			if !IsValidBankAccountKind(b.BankAccountKind) {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("bankAccountKind", errors.New("bankAccountKind must be deposit or credit-card for bank:* bindings")))))
			}
			if err := ensureBudget(); err != nil {
				return err
			}
			wantCreditCard := b.BankAccountKind == BankAccountKindCreditCard
			for _, p := range budgetPlan.BankPostings {
				if p.Destination != rawID {
					continue
				}
				if p.CreditCard != wantCreditCard {
					existingKind := BankAccountKindDeposit
					if p.CreditCard {
						existingKind = BankAccountKindCreditCard
					}
					return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("bankAccountKind", fmt.Errorf("bankAccountKind %q conflicts with existing %s postings on bank destination %q", b.BankAccountKind, existingKind, rawID)))))
				}
			}

		case SourceTargetCard:
			if err := ensureBudget(); err != nil {
				return err
			}
			found := false
			for _, c := range budgetPlan.Cards {
				if c.ID == rawID {
					found = true
					break
				}
			}
			if !found {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("saved card %q does not exist", rawID)))))
			}

		case SourceTargetAccount:
			acct, err := readInvestmentAccount(tx, rawID)
			if err != nil {
				if errors.Is(err, household.ErrNotFound) {
					return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("investment account %q does not exist", rawID)))))
				}
				return err
			}
			if acct.Account.Archived {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("investment account %q is archived", rawID)))))
			}

		case SourceTargetLoan:
			if err := ensureBudget(); err != nil {
				return err
			}
			loan, err := findLenderLoan(budgetPlan, rawID)
			if err != nil {
				if errors.Is(err, household.ErrNotFound) {
					return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("lender loan %q does not exist", rawID)))))
				}
				return err
			}
			if loan.Archived {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("lender loan %q is archived", rawID)))))
			}

		case SourceTargetProperty:
			prop, err := readRealEstateProperty(tx, rawID)
			if err != nil {
				if errors.Is(err, household.ErrNotFound) {
					return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("real estate property %q does not exist", rawID)))))
				}
				return err
			}
			if prop.Property.Archived {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("real estate property %q is archived", rawID)))))
			}

		case SourceTargetOther:
			if _, _, err := readActiveOtherAsset(tx, rawID); err != nil {
				if errors.Is(err, ErrNotFound) {
					return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("other asset %q does not exist or is archived", rawID)))))
				}
				return err
			}

		case SourceTargetGrant:
			grant, err := readEquityGrant(tx, rawID)
			if err != nil {
				if errors.Is(err, household.ErrNotFound) {
					return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("equity grant %q does not exist", rawID)))))
				}
				return err
			}
			if grant.Grant.Archived {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("equity grant %q is archived", rawID)))))
			}

		case SourceTargetEntity:
			if _, _, err := readActiveHouseholdEntity(tx, rawID); err != nil {
				if errors.Is(err, ErrNotFound) {
					return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("household entity %q does not exist or is archived", rawID)))))
				}
				return err
			}

		default:
			return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("unsupported source target kind %q", kind)))))
		}
	}
	return nil
}

type targetDomainRankKey struct {
	targetRef SourceTargetRef
	domain    DataSourceDomain
	rank      int
}

type activeBankKindRecord struct {
	sourceID string
	kind     string
}

func validateDataSourceAuthorityPrecedenceTx(tx household.Reader, sourceID string, payload DataSource, bindings []indexedAccountSourceBinding) error {
	activeSources, err := listActiveDataSourcesTx(tx)
	if err != nil {
		return err
	}
	bindingRanks := make(map[targetDomainRankKey]string)
	pricesRanks := make(map[int]string)
	bankKinds := make(map[SourceTargetRef]activeBankKindRecord)
	for _, other := range activeSources {
		if other.Payload.ID == sourceID {
			continue
		}
		if pol, ok := other.Payload.DomainPolicies[DataSourceDomainPrices]; ok && pol.GlobalAuthorityRank != nil {
			if _, exists := pricesRanks[*pol.GlobalAuthorityRank]; !exists {
				pricesRanks[*pol.GlobalAuthorityRank] = other.Payload.ID
			}
		}
		for _, b := range other.Payload.Bindings {
			if b.TargetRef.Kind() == SourceTargetBank && b.BankAccountKind != "" {
				if _, exists := bankKinds[b.TargetRef]; !exists {
					bankKinds[b.TargetRef] = activeBankKindRecord{
						sourceID: other.Payload.ID,
						kind:     b.BankAccountKind,
					}
				}
			}
			for _, d := range b.SupportedDomains {
				rank := b.DomainAuthority[d]
				k := targetDomainRankKey{targetRef: b.TargetRef, domain: d, rank: rank}
				if _, exists := bindingRanks[k]; !exists {
					bindingRanks[k] = other.Payload.ID
				}
			}
		}
	}

	if pol, ok := payload.DomainPolicies[DataSourceDomainPrices]; ok && pol.GlobalAuthorityRank != nil {
		rank := *pol.GlobalAuthorityRank
		if conflictID, dup := pricesRanks[rank]; dup {
			return contractjson.At("payload", contractjson.At("domainPolicies", contractjson.At(string(DataSourceDomainPrices), contractjson.At("globalAuthorityRank", fmt.Errorf("globalAuthorityRank %d for domain %q conflicts with active data source %q", rank, DataSourceDomainPrices, conflictID)))))
		}
	}

	for _, item := range bindings {
		idx := strconv.Itoa(item.origIdx)
		b := item.binding
		if b.TargetRef.Kind() == SourceTargetBank {
			if existing, ok := bankKinds[b.TargetRef]; ok && existing.kind != b.BankAccountKind {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("bankAccountKind", fmt.Errorf("bankAccountKind %q conflicts with active data source %q binding (%s) on %q", b.BankAccountKind, existing.sourceID, existing.kind, b.TargetRef)))))
			}
		}
		for _, d := range b.SupportedDomains {
			rank := b.DomainAuthority[d]
			k := targetDomainRankKey{targetRef: b.TargetRef, domain: d, rank: rank}
			if conflictID, dup := bindingRanks[k]; dup {
				return contractjson.At("payload", contractjson.At("bindings", contractjson.At(idx, contractjson.At("domainAuthority", contractjson.At(string(d), fmt.Errorf("authority rank %d for (%s, %s) conflicts with active data source %q", rank, b.TargetRef, d, conflictID))))))
			}
		}
	}
	return nil
}

func saveDataSourceTx(ctx context.Context, tx household.Writer, now time.Time, req SaveDataSourceRequest) (VersionedEnvelope[DataSource], error) {
	var zero VersionedEnvelope[DataSource]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	rawBindings := slices.Clone(req.Payload.Bindings)
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	bindingsInCallerOrder := mapBindingsToCallerOrder(rawBindings, canonReq.Payload.Bindings)

	newPayloadRaw, err := json.Marshal(canonReq.Payload)
	if err != nil {
		return zero, err
	}

	id := canonReq.Payload.ID
	var (
		nextRev int64
		curEnv  VersionedEnvelope[DataSource]
		isNoOp  bool
	)
	curRev, activeEnv, err := loadActiveDataSourceTx(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("data source %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("data source %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		curPayloadRaw, marshalErr := json.Marshal(activeEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		if bytes.Equal(newPayloadRaw, curPayloadRaw) &&
			canonReq.EffectiveAt == activeEnv.EffectiveAt &&
			canonReq.ActorEntityID == activeEnv.ActorEntityID &&
			canonReq.SourceDocID == activeEnv.SourceDocID &&
			canonReq.ProposalID == activeEnv.ProposalID {
			curEnv = activeEnv
			isNoOp = true
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, dataSourceRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("data source %q not found", id))
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: dataSourceRevisionCollection,
				Parts:      []string{id, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeDataSourceStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored data source %q latest revision %d has status %q without active current row", id, latestRev, latestEnv.Status)
			}
			if canonReq.ExpectedRevision.IsEmpty() {
				if latestRev == math.MaxInt64 {
					return zero, contractjson.At("expectedRevision", errors.New("revision exceeds maximum counter value"))
				}
				nextRev = latestRev + 1
			} else {
				nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, latestRev)
				if err != nil {
					if errors.Is(err, ErrRevisionConflict) {
						return zero, errRevisionConflict(fmt.Sprintf("archived data source %q is at revision %s", id, RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	if err := validateDataSourceProvenanceRefsTx(tx, canonReq.ActorEntityID, canonReq.SourceDocID); err != nil {
		return zero, err
	}
	if err := validateDataSourceBindingsTargetsTx(ctx, tx, bindingsInCallerOrder); err != nil {
		return zero, err
	}
	if err := validateDataSourceAuthorityPrecedenceTx(tx, id, canonReq.Payload, bindingsInCallerOrder); err != nil {
		return zero, err
	}
	if isNoOp {
		return curEnv, nil
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[DataSource]{
		SchemaVersion: DataSourceSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeDataSourceCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  dataSourceCollection,
		RevisionCollection: dataSourceRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      DataSourceSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        canonReq.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      canonReq.ActorEntityID,
		SourceDocID:        canonReq.SourceDocID,
		ProposalID:         canonReq.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// SaveDataSource creates, replaces, or monotonically re-adopts a DataSource in
// one atomic transaction over v1/datasource and append-only v1/datasourcerev
// using C0 WriteDual.
//
// Pre-write canonicalization, binding uniqueness, and offline credential/secret
// scanning (ValidateNoCredentialMaterial) run before opening a write
// transaction. Inside the transaction, SaveDataSource atomically enforces:
//   - active target referential integrity across all 8 SourceTargetKinds
//     (bank:, card:, account:, loan:, property:, other:, grant:, entity:) and
//     bankAccountKind agreement with existing BankPostings.CreditCard and active
//     bank bindings;
//   - optional active C1 ActorEntityID and C2 SourceDocID references;
//   - strict total-order authority precedence across all active DataSource
//     records forbidding duplicate (targetRef, domain, authorityRank) and
//     duplicate (prices, globalAuthorityRank);
//   - optimistic concurrency (ErrAlreadyExists on duplicate active create,
//     ErrRevisionConflict on stale expectedRevision, guarded no-op on identical
//     canonical update, and monotonic re-adoption after C0 tombstone archive).
func (h *Household) SaveDataSource(ctx context.Context, req SaveDataSourceRequest) (VersionedEnvelope[DataSource], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[DataSource]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DataSource], error) {
		return saveDataSourceTx(ctx, tx, time.Now().UTC(), req)
	})
}

// GetDataSource returns the DataSource envelope identified by req.ID. When
// req.AsOf is empty it reads the current active row from v1/datasource; when
// req.AsOf is supplied (YYYY-MM-DD) it resolves bi-temporally from
// v1/datasourcerev via storage.ReadAsOf. Returns ErrNotFound when absent or
// tombstoned, and fails closed with ErrUnsupportedSchemaVersion when a stored
// envelope has schemaVersion > DataSourceSchemaVersion.
func (h *Household) GetDataSource(ctx context.Context, req GetDataSourceRequest) (VersionedEnvelope[DataSource], error) {
	var zero VersionedEnvelope[DataSource]
	if err := req.Validate(); err != nil {
		return zero, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[DataSource], error) {
		if req.AsOf == "" {
			_, env, err := loadActiveDataSourceTx(tx, req.ID)
			return env, err
		}
		env, ok, err := readDataSourceAsOfTx(tx, req.ID, req.AsOf)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, errNotFound(fmt.Sprintf("data source %q not found as of %s", req.ID, req.AsOf))
		}
		return *env, nil
	})
}

func dataSourceMatchesFilter(ds DataSource, req ListDataSourcesRequest) bool {
	if req.Kind != "" && ds.Kind != req.Kind {
		return false
	}
	if !req.TargetRef.IsEmpty() {
		matched := false
		for _, b := range ds.Bindings {
			if b.TargetRef != req.TargetRef {
				continue
			}
			if req.Domain != "" && !slices.Contains(b.SupportedDomains, req.Domain) {
				continue
			}
			matched = true
			break
		}
		if !matched {
			return false
		}
	} else if req.Domain != "" {
		if !slices.Contains(ds.SupportedDomains, req.Domain) {
			return false
		}
	}
	return true
}

// ListDataSources returns DataSource envelopes sorted ascending by ID,
// optionally filtered by targetRef, domain, kind, and includeArchived.
// When both targetRef and domain are supplied, only sources whose binding for
// targetRef declares domain are returned. Returns an empty non-nil slice on
// zero matches.
func (h *Household) ListDataSources(ctx context.Context, req ListDataSourcesRequest) ([]VersionedEnvelope[DataSource], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if !req.TargetRef.IsEmpty() {
		canonRef, err := ParseSourceTargetRef(string(req.TargetRef))
		if err != nil {
			return nil, contractjson.At("targetRef", err)
		}
		req.TargetRef = canonRef
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[DataSource], error) {
		var (
			all []VersionedEnvelope[DataSource]
			err error
		)
		if req.IncludeArchived {
			all, err = listAllDataSourcesTx(tx)
		} else {
			all, err = listActiveDataSourcesTx(tx)
		}
		if err != nil {
			return nil, err
		}
		out := make([]VersionedEnvelope[DataSource], 0, len(all))
		for _, env := range all {
			if dataSourceMatchesFilter(env.Payload, req) {
				out = append(out, env)
			}
		}
		return out, nil
	})
}

func archiveDataSourceTx(tx household.Writer, now time.Time, req ArchiveDataSourceRequest) (VersionedEnvelope[DataSource], error) {
	var zero VersionedEnvelope[DataSource]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := loadActiveDataSourceTx(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("data source %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}
	if err := validateDataSourceProvenanceRefsTx(tx, req.ActorEntityID, req.SourceDocID); err != nil {
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  dataSourceCollection,
		RevisionCollection: dataSourceRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      DataSourceSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        req.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      req.ActorEntityID,
		SourceDocID:        req.SourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            json.RawMessage(payloadRaw),
	}); err != nil {
		return zero, err
	}
	return VersionedEnvelope[DataSource]{
		SchemaVersion: DataSourceSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusTombstoned,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       curEnv.Payload,
	}, nil
}

// ArchiveDataSource tombstones the active DataSource identified by req.ID at
// req.ExpectedRevision == N in one atomic transaction via
// storage.TombstoneDual, appending tombstoned revision N+1 to v1/datasourcerev
// and deleting the active row from v1/datasource so its authority ranks are
// freed for subsequent active sources while preserving immutable revision
// history for bi-temporal AsOf replay.
func (h *Household) ArchiveDataSource(ctx context.Context, req ArchiveDataSourceRequest) (VersionedEnvelope[DataSource], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[DataSource]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[DataSource], error) {
		return archiveDataSourceTx(tx, time.Now().UTC(), req)
	})
}
