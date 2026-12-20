package planning_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func stagingTestRawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal(%T): %v", v, err)
	}
	return json.RawMessage(raw)
}

func stagingTestMandate(cashFloorCents, materialityCents int64) planning.HouseholdMandate {
	return planning.HouseholdMandate{
		CashReserveFloor:    planning.USDFromCents(cashFloorCents),
		CashReserveTarget:   planning.USDFromCents(cashFloorCents + 1500000),
		MonthlyInvestTarget: planning.USDFromCents(250000),
		AllocationTargets: []planning.MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
			{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 300},
			{AssetClass: "bonds", TargetBps: 1000, BandBps: 200},
		},
		MaxSingleStockBps:           1000,
		MinUmbrellaCoverageRatioBps: 10000,
		TaxPriorityOrder: []string{
			planning.TaxPriority401kMatch,
			planning.TaxPriorityHSA,
			planning.TaxPriorityRothIRA,
			planning.TaxPriorityTaxableBrokerage,
		},
		AlertMaterialityUSD: planning.USDFromCents(materialityCents),
		FamilyPriorities:    []string{},
	}
}

func TestOpenProposalStagingValidation(t *testing.T) {
	ctx := t.Context()

	// Empty or whitespace path fails before opening anything.
	for _, bad := range []string{"", "   ", "\t\n"} {
		if _, err := planning.OpenProposalStaging(ctx, bad); err == nil {
			t.Fatalf("OpenProposalStaging(%q) expected error, got nil", bad)
		}
	}

	// Cancelled context fails before touching disk.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	cancelledPath := filepath.Join(t.TempDir(), "cancelled.sqlite")
	if _, err := planning.OpenProposalStaging(cancelledCtx, cancelledPath); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled OpenProposalStaging err = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(cancelledPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled OpenProposalStaging created %s", cancelledPath)
	}

	// Missing SQLite file fails closed and MUST NOT create a file (under both default and planfi_nosqlite).
	tmpDir := t.TempDir()
	missingPath := filepath.Join(tmpDir, "missing-household.sqlite")
	if _, err := planning.OpenProposalStaging(ctx, missingPath); err == nil {
		t.Fatal("OpenProposalStaging(missing) expected error, got nil")
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Stat(missingPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("OpenProposalStaging(missing) created unexpected file %s", missingPath+suffix)
		}
	}

	// SQLite-specific empty and invalid file checks.
	t.Run("sqlite_empty_and_non_planfi", func(t *testing.T) {
		requireSQLite(t)

		emptyPath := filepath.Join(tmpDir, "empty.sqlite")
		if err := os.WriteFile(emptyPath, nil, 0600); err != nil {
			t.Fatalf("WriteFile(empty): %v", err)
		}
		if _, err := planning.OpenProposalStaging(ctx, emptyPath); err == nil {
			t.Fatal("OpenProposalStaging(empty) expected error, got nil")
		}
		if info, err := os.Stat(emptyPath); err != nil || info.Size() != 0 {
			t.Fatalf("empty file mutated: info=%v err=%v", info, err)
		}

		badPath := filepath.Join(tmpDir, "not-planfi.sqlite")
		if err := os.WriteFile(badPath, []byte("not a valid sqlite db"), 0600); err != nil {
			t.Fatalf("WriteFile(bad): %v", err)
		}
		rawBefore, err := os.ReadFile(badPath)
		if err != nil {
			t.Fatalf("ReadFile(bad): %v", err)
		}
		beforeSum := sha256.Sum256(rawBefore)
		if _, err := planning.OpenProposalStaging(ctx, badPath); err == nil {
			t.Fatal("OpenProposalStaging(non-planfi) expected error, got nil")
		}
		rawAfter, err := os.ReadFile(badPath)
		if err != nil {
			t.Fatalf("ReadFile(bad after): %v", err)
		}
		afterSum := sha256.Sum256(rawAfter)
		if hex.EncodeToString(beforeSum[:]) != hex.EncodeToString(afterSum[:]) {
			t.Fatal("OpenProposalStaging mutated non-PlanFi file bytes")
		}
	})
}

func TestOpenProposalStagingSecurityFence(t *testing.T) {
	ctx := t.Context()

	type harness struct {
		name string
		open func(t *testing.T) (full *planning.Household, staged *planning.Household)
	}

	// Register a custom in-memory scheme to exercise planning.OpenProposalStaging
	// cleanly under both default builds and -tags planfi_nosqlite.
	schemeStores := map[string]household.Store{}
	const customScheme = "planfistagingmem"
	if err := planning.RegisterStore(customScheme, func(_ context.Context, target string) (household.Store, error) {
		key := strings.TrimPrefix(target, customScheme+"://")
		st, ok := schemeStores[key]
		if !ok {
			return nil, os.ErrNotExist
		}
		return st, nil
	}); err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("RegisterStore(%s): %v", customScheme, err)
	}

	harnesses := []harness{
		{
			name: "memory_wrapper",
			open: func(t *testing.T) (*planning.Household, *planning.Household) {
				mem := memory.New()
				full, err := planning.WithStore(mem)
				if err != nil {
					t.Fatalf("WithStore(full): %v", err)
				}
				staged, err := planning.WithStore(storage.ProposalStagingStore(mem))
				if err != nil {
					t.Fatalf("WithStore(staged): %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				return full, staged
			},
		},
		{
			name: "memory_registered_scheme",
			open: func(t *testing.T) (*planning.Household, *planning.Household) {
				mem := memory.New()
				schemeStores["hh-1"] = mem
				t.Cleanup(func() {
					delete(schemeStores, "hh-1")
					_ = mem.Close()
				})
				full, err := planning.WithStore(mem)
				if err != nil {
					t.Fatalf("WithStore(full): %v", err)
				}
				staged, err := planning.OpenProposalStaging(ctx, customScheme+"://hh-1")
				if err != nil {
					t.Fatalf("OpenProposalStaging(custom scheme): %v", err)
				}
				return full, staged
			},
		},
		{
			name: "sqlite_v19",
			open: func(t *testing.T) (*planning.Household, *planning.Household) {
				requireSQLite(t)
				dbPath := filepath.Join(t.TempDir(), "household-staging-v19.sqlite")
				full, err := planning.Open(ctx, dbPath)
				if err != nil {
					t.Fatalf("planning.Open(sqlite): %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := planning.OpenProposalStaging(ctx, dbPath)
				if err != nil {
					t.Fatalf("planning.OpenProposalStaging(sqlite): %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		},
	}

	for _, hCase := range harnesses {
		t.Run(hCase.name, func(t *testing.T) {
			full, staged := hCase.open(t)

			// Seed canonical household records via the full household handle.
			if _, err := full.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1234567), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := full.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(alex): %v", err)
			}
			if _, err := full.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:     stagingTestMandate(2500000, 50000),
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdMandate: %v", err)
			}

			// 1. View/read operations across canonical collections work via staged household.
			mandate, err := staged.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{})
			if err != nil {
				t.Fatalf("GetHouseholdMandate on staged household: %v", err)
			}
			if mandate.Payload.CashReserveFloor != planning.USDFromCents(2500000) {
				t.Fatalf("mandate CashReserveFloor = %v, want $25,000.00", mandate.Payload.CashReserveFloor)
			}
			records, err := staged.BudgetRecords(ctx)
			openingCash, ok := records.OpeningCash.Value()
			if err != nil || !ok || openingCash.Amount != planning.USDFromCents(1234567) {
				t.Fatalf("BudgetRecords on staged household = (%+v, %v)", records, err)
			}
			stateBefore, err := staged.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(before): %v", err)
			}

			// 2. StageChangeProposal succeeds (writes ONLY v1/changeproposal and v1/changeproposalrev).
			stageReq := planning.StageChangeProposalRequest{
				ID:          "prop-stage-01",
				Title:       "Raise cash floor and add spouse",
				Summary:     "Dry-run and stage mandate update plus Jordan entity without mutating canonical records.",
				ProposedBy:  "mcp-agent",
				EffectiveAt: "2026-06-15",
				Operations: []planning.ChangeProposalOperation{
					{
						Op:               planning.ChangeProposalOpSaveHouseholdMandate,
						TargetRef:        planning.AuditLogTargetRef{Domain: "household-mandate", KeyParts: []string{planning.HouseholdMandateDefaultID}},
						ExpectedRevision: planning.RevisionFromInt64(1),
						Payload:          stagingTestRawJSON(t, stagingTestMandate(3500000, 40000)),
					},
					{
						Op:        planning.ChangeProposalOpSaveHouseholdEntity,
						TargetRef: planning.AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"jordan"}},
						Payload: stagingTestRawJSON(t, planning.HouseholdEntity{
							ID:          "jordan",
							Kind:        planning.HouseholdEntityPerson,
							DisplayName: "Jordan Rivera",
						}),
					},
				},
			}
			stageRes, err := staged.StageChangeProposal(ctx, stageReq)
			if err != nil {
				t.Fatalf("StageChangeProposal on OpenProposalStaging: %v", err)
			}
			if stageRes.Proposal.Payload.Status != planning.ChangeProposalStatusPending || len(stageRes.DiffPreview.Operations) != 2 {
				t.Fatalf("unexpected stageRes: %+v", stageRes)
			}

			// Preview, Get, and List all succeed on staged household.
			if _, err := staged.PreviewChangeProposal(ctx, planning.PreviewChangeProposalRequest{ProposalID: "prop-stage-01"}); err != nil {
				t.Fatalf("PreviewChangeProposal: %v", err)
			}
			gotProp, err := staged.GetChangeProposal(ctx, planning.GetChangeProposalRequest{ID: "prop-stage-01"})
			if err != nil || gotProp.Payload.ID != "prop-stage-01" {
				t.Fatalf("GetChangeProposal = (%+v, %v)", gotProp, err)
			}
			props, err := staged.ListChangeProposals(ctx, planning.ListChangeProposalsRequest{})
			if err != nil || len(props) != 1 {
				t.Fatalf("ListChangeProposals = (%d, %v), want (1, nil)", len(props), err)
			}

			// Staging writes ONLY changeProposals; every canonical domain must remain unchanged.
			stateAfterStage, err := staged.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after stage): %v", err)
			}
			if stateAfterStage.ChangeProposals.Count != stateBefore.ChangeProposals.Count+1 ||
				stateAfterStage.ChangeProposals.Digest == stateBefore.ChangeProposals.Digest {
				t.Fatalf("changeProposals domain did not advance after staging: before=%+v after=%+v", stateBefore.ChangeProposals, stateAfterStage.ChangeProposals)
			}
			if stateAfterStage.Digest == stateBefore.Digest {
				t.Fatalf("overall StateSummary digest did not reflect staged changeProposal: %s", stateAfterStage.Digest)
			}
			if stateBefore.Budget != stateAfterStage.Budget ||
				stateBefore.BudgetCursor != stateAfterStage.BudgetCursor ||
				stateBefore.Bank != stateAfterStage.Bank ||
				stateBefore.Envelopes != stateAfterStage.Envelopes ||
				stateBefore.Loans != stateAfterStage.Loans ||
				stateBefore.Scenarios != stateAfterStage.Scenarios ||
				!maps.Equal(stateBefore.ScenarioRevisions, stateAfterStage.ScenarioRevisions) ||
				stateBefore.Accounts != stateAfterStage.Accounts ||
				!maps.Equal(stateBefore.AccountRevisions, stateAfterStage.AccountRevisions) ||
				stateBefore.Quotes != stateAfterStage.Quotes ||
				stateBefore.Currency != stateAfterStage.Currency ||
				stateBefore.ReportingCurrency != stateAfterStage.ReportingCurrency ||
				stateBefore.Reference != stateAfterStage.Reference ||
				stateBefore.Reviews != stateAfterStage.Reviews ||
				stateBefore.HouseholdEntities != stateAfterStage.HouseholdEntities ||
				stateBefore.EstateInstruments != stateAfterStage.EstateInstruments ||
				stateBefore.OwnershipEdges != stateAfterStage.OwnershipEdges ||
				stateBefore.Documents != stateAfterStage.Documents ||
				stateBefore.Advisors != stateAfterStage.Advisors ||
				stateBefore.OtherAssets != stateAfterStage.OtherAssets ||
				stateBefore.InsurancePolicies != stateAfterStage.InsurancePolicies ||
				stateBefore.HouseholdMandate != stateAfterStage.HouseholdMandate ||
				stateBefore.DecisionRecords != stateAfterStage.DecisionRecords ||
				stateBefore.ExceptionStates != stateAfterStage.ExceptionStates ||
				stateBefore.MonthlyCloses != stateAfterStage.MonthlyCloses ||
				stateBefore.DataSources != stateAfterStage.DataSources ||
				stateBefore.SyncCoverages != stateAfterStage.SyncCoverages ||
				stateBefore.SourceRecords != stateAfterStage.SourceRecords {
				t.Fatalf("canonical domains changed after staging:\nbefore=%+v\nafter=%+v", stateBefore, stateAfterStage)
			}
			changesAfterStage, err := staged.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &stateBefore})
			if err != nil {
				t.Fatalf("StateChanges(after stage): %v", err)
			}
			if changesAfterStage.FullResyncRequired || !slices.Equal(changesAfterStage.ChangedDomains, []string{"changeProposals"}) {
				t.Fatalf("StateChanges after staging = (fullResync=%v, changedDomains=%v), want (false, [changeProposals])",
					changesAfterStage.FullResyncRequired, changesAfterStage.ChangedDomains)
			}

			// 3. Direct canonical writes MUST fail closed with planning.ErrWriteNotPermitted.
			if _, err := staged.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				Payload:          stagingTestMandate(100000, 10000),
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: planning.RevisionFromInt64(1),
			}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("SaveHouseholdMandate on staged err = %v, want ErrWriteNotPermitted", err)
			}
			if _, err := staged.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "evil", Kind: planning.HouseholdEntityPerson, DisplayName: "Evil"},
				EffectiveAt: "2026-06-15",
			}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("SaveHouseholdEntity on staged err = %v, want ErrWriteNotPermitted", err)
			}
			if _, err := staged.SetOpeningCash(ctx, "2026-06-02", planning.USDFromCents(100), openingCash.Revision); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("SetOpeningCash on staged err = %v, want ErrWriteNotPermitted", err)
			}
			if _, err := staged.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
				Payload: planning.DecisionRecord{
					ID:             "dec-blocked",
					Title:          "Blocked decision",
					Status:         planning.DecisionStatusProposed,
					Category:       planning.DecisionCategoryOther,
					SnapshotDigest: strings.Repeat("a", 64),
					Summary:        "Must fail on proposal staging store.",
					Rationale:      "Fence test.",
					Alternatives:   []planning.DecisionAlternative{},
					ApprovedBy:     []string{"alex"},
					DecidedAt:      "2026-06-15",
				},
				EffectiveAt: "2026-06-15",
			}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("SaveDecisionRecord on staged err = %v, want ErrWriteNotPermitted", err)
			}
			if _, err := staged.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
				Payload: planning.ExceptionState{
					Fingerprint: "fp-blocked",
					Status:      planning.ExceptionStatusAcknowledged,
					Note:        "Must fail on proposal staging store.",
				},
				EffectiveAt: "2026-06-15",
			}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("SaveExceptionState on staged err = %v, want ErrWriteNotPermitted", err)
			}

			// 4. CommitChangeProposal on staged household MUST fail closed with ErrWriteNotPermitted
			// and roll back cleanly (proposal stays pending rev 1, canonical records untouched).
			if _, err := staged.CommitChangeProposal(ctx, planning.CommitChangeProposalRequest{
				ID:               "prop-stage-01",
				ExpectedRevision: planning.RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				t.Fatalf("CommitChangeProposal on staged err = %v, want ErrWriteNotPermitted", err)
			}
			propAfterBlockedCommit, err := staged.GetChangeProposal(ctx, planning.GetChangeProposalRequest{ID: "prop-stage-01"})
			if err != nil {
				t.Fatalf("GetChangeProposal after blocked commit: %v", err)
			}
			if propAfterBlockedCommit.Revision != planning.RevisionFromInt64(1) || propAfterBlockedCommit.Payload.Status != planning.ChangeProposalStatusPending {
				t.Fatalf("proposal mutated after blocked commit: rev=%q status=%q", propAfterBlockedCommit.Revision, propAfterBlockedCommit.Payload.Status)
			}
			mandateStillSeeded, err := staged.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{})
			if err != nil || mandateStillSeeded.Payload.CashReserveFloor != planning.USDFromCents(2500000) {
				t.Fatalf("mandate mutated after blocked commit: %+v, err=%v", mandateStillSeeded, err)
			}
			entities, err := staged.ListHouseholdEntities(ctx)
			if err != nil || len(entities) != 1 || entities[0].Payload.ID != "alex" {
				t.Fatalf("entities mutated after blocked commit: %+v, err=%v", entities, err)
			}

			// 5. Full read-write household CAN commit the proposal staged via OpenProposalStaging.
			commitRes, err := full.CommitChangeProposal(ctx, planning.CommitChangeProposalRequest{
				ID:               "prop-stage-01",
				ExpectedRevision: planning.RevisionFromInt64(1),
				ApprovedBy:       []string{"alex"},
			})
			if err != nil {
				t.Fatalf("full.CommitChangeProposal: %v", err)
			}
			if commitRes.Proposal.Payload.Status != planning.ChangeProposalStatusCommitted {
				t.Fatalf("committed status = %q, want committed", commitRes.Proposal.Payload.Status)
			}
			mandateCommitted, err := staged.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{})
			if err != nil || mandateCommitted.Payload.CashReserveFloor != planning.USDFromCents(3500000) {
				t.Fatalf("staged View did not observe committed mandate: %+v, err=%v", mandateCommitted, err)
			}
		})
	}
}
