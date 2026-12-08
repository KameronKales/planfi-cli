package planning

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/KameronKales/planfi-cli/internal/budget"
)

// CSVReferenceChoice assigns a missing CSV reference or links an issuer FITID to a local posting.
type CSVReferenceChoice struct {
	Action           string `json:"action"`
	FITID            string `json:"fitId"`
	CandidateVersion string `json:"candidateVersion"`
}

// CSVReferenceReview reports exact same-account posting candidates. SavedFITID
// is present only after the household committed a choice for this original row.
type CSVReferenceReview struct {
	// RequiresNewFITID means the supplied issuer ID is already a household posting key.
	// For a distinct purchase, choose a fresh canonical fitId and retain the raw issuer alias.
	RequiresNewFITID     bool `json:"requiresNewFitId,omitempty"`
	nativeID, resolution string
	RowToken             string   `json:"rowToken"`
	CandidateVersion     string   `json:"candidateVersion"`
	CandidateFITIDs      []string `json:"candidateFitIds"`
	SavedFITID           string   `json:"savedFitId,omitempty"`
}

func (r bankTransaction) matchesConfirmedTransfer(old budget.BankPosting, selected BankTransferSelection) bool {
	if selected.ID == "" || old.TransferID != selected.ID || old.Counterparty != selected.Counterparty || old.CardPayment != selected.CardPayment {
		return false
	}
	if r.line != 0 && old.BankKind == "XFER" {
		return r.kind == "DEBIT" || r.kind == "CREDIT"
	}
	return r.kind == "XFER" && old.FromCSV && (old.BankKind == "DEBIT" || old.BankKind == "CREDIT")
}

type csvPostingDetails struct {
	date, payee string
	cents       int64
}

func issuerReferenceScope(bank, account, destination string) string {
	return "issuer/" + csvReviewDigest([3]string{bank, account, destination}) + "/"
}

func csvReviewDigest(value any) string {
	b, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Active candidates are indexed by all matching bank fields. Only locally
// assigned references without an established issuer identity may receive one.
type csvReferenceIndex struct {
	known       map[string]budget.BankPosting
	corrections map[string]budget.BankCorrection
	saved       map[string]string
	linked      map[string]bool
	all, local  map[csvPostingDetails][]string
	file, scope string
}

func newCSVReferenceIndex(q BankStatementRequest, resolvedMapping *BankCSVMapping, known map[string]budget.BankPosting, corrections map[string]budget.BankCorrection, saved map[string]string) (*csvReferenceIndex, error) {
	idx := &csvReferenceIndex{known: known, corrections: corrections, saved: saved, linked: map[string]bool{},
		all: map[csvPostingDetails][]string{}, local: map[csvPostingDetails][]string{}, scope: issuerReferenceScope(q.BankID, q.AccountID, q.Destination)}
	if resolvedMapping != nil && resolvedMapping.ReferencePolicy == "review_missing" {
		mapping := *resolvedMapping
		if mapping.AccountType == "" {
			mapping.AccountType = "deposit"
		}
		idx.file = csvReviewDigest([]any{"csv-reference-v1", q.BankID, q.AccountID, q.Destination, mapping, q.CSVSourceID, q.Statement})
	} else if q.CSVSourceID != "" {
		return nil, errors.New("csvSourceId requires referencePolicy review_missing")
	}
	for token, id := range saved {
		if strings.HasPrefix(token, idx.scope) {
			idx.linked[id] = true
		}
	}
	for id, p := range known {
		if p.Deleted {
			continue
		}
		details := csvPostingDetails{p.Date, p.Name, p.Cents}
		if p.LastCorrectionID != "" {
			id = p.LastCorrectionID
		}
		idx.all[details] = append(idx.all[details], id)
		if p.LocallyNamed && p.LastCorrectionID == "" && !idx.linked[id] {
			idx.local[details] = append(idx.local[details], id)
		}
	}
	for _, candidates := range []map[csvPostingDetails][]string{idx.all, idx.local} {
		for _, ids := range candidates {
			slices.Sort(ids)
		}
	}
	return idx, nil
}

func (idx *csvReferenceIndex) issuerKey(id string) string { return idx.scope + csvReviewDigest(id) }

func (idx *csvReferenceIndex) preview(r *bankTransaction) error {
	key := idx.issuerKey(r.id)
	if r.action != "" {
		if idx.saved[key] != "" {
			return fmt.Errorf("correction FITID %q already identifies an ordinary issuer transaction", r.id)
		}
		if local := idx.saved[idx.issuerKey(r.target)]; local != "" {
			r.target = local
		} else if target, exists := idx.known[r.target]; exists && (target.LocallyNamed || idx.linked[r.target]) {
			return fmt.Errorf("correction target %q has no confirmed issuer identity; preview the original issuer transaction and resolve its reference before applying a correction", r.target)
		}
		return nil
	}
	details := csvPostingDetails{r.date, r.name, r.amount.Cents()}
	ids := idx.all[details]
	requiresNewID := false
	if r.id == "" {
		// The physical line distinguishes identical records only inside this exact source.
		key = csvReviewDigest([2]string{idx.file, strconv.Itoa(r.line)})
	} else {
		old, existing := idx.known[r.id]
		_, corrected := idx.corrections[r.id]
		ids = idx.local[details]
		if idx.saved[key] == "" {
			requiresNewID = existing && (old.LocallyNamed || idx.linked[r.id])
			if !requiresNewID && (existing || corrected || len(ids) == 0) {
				return nil
			}
		}
	}
	if ids == nil {
		ids = []string{}
	}
	v := &CSVReferenceReview{nativeID: r.id, RowToken: key, CandidateFITIDs: ids, SavedFITID: idx.saved[key],
		RequiresNewFITID: requiresNewID, CandidateVersion: csvReviewDigest([]any{key, r.date, r.name, r.amount.Cents(), ids, requiresNewID}),
		resolution: idx.saved[key]}
	r.review = v
	return nil
}

func reviewCSVReferences(q BankStatementRequest, resolvedMapping *BankCSVMapping, rows []bankTransaction, known map[string]budget.BankPosting, corrections map[string]budget.BankCorrection, saved map[string]string) error {
	idx, err := newCSVReferenceIndex(q, resolvedMapping, known, corrections, saved)
	if err != nil {
		return err
	}
	usedIDs := map[string]bool{}
	nativeIDs := map[string]bool{}
	for _, r := range rows {
		if r.id != "" {
			nativeIDs[r.id] = true
		}
	}
	usedChoices := 0
	for i := range rows {
		r := &rows[i]
		if err := idx.preview(r); err != nil {
			return err
		}
		resolution := r.id
		if v := r.review; v != nil {
			if choice, ok := q.CSVReferences[v.RowToken]; ok {
				usedChoices++
				if err := v.validateChoice(choice, known, corrections); err != nil {
					return fmt.Errorf("transaction %d: %w", i+1, err)
				}
				if v.SavedFITID == "" && choice.Action == "new" && (saved[idx.issuerKey(choice.FITID)] != "" || choice.FITID != r.id && nativeIDs[choice.FITID]) {
					return fmt.Errorf("new reference %q belongs to an issuer transaction", choice.FITID)
				}
				v.resolution = choice.FITID
			}
			resolution = v.resolution
			if r.id == "" {
				r.id = resolution
			}
		}
		if resolution != "" {
			if usedIDs[resolution] {
				return fmt.Errorf("transaction %d: duplicate reference %q in this export; each purchase needs its own reference", i+1, resolution)
			}
			usedIDs[resolution] = true
		}
	}
	if usedChoices != len(q.CSVReferences) {
		return errors.New("csvReferences contains a token outside the current account, source or mapping; preview again")
	}
	return nil
}

func (r *CSVReferenceReview) validateChoice(choice CSVReferenceChoice, known map[string]budget.BankPosting, corrections map[string]budget.BankCorrection) error {
	id := choice.FITID
	if id == "" || strings.TrimSpace(id) != id || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errors.New("supply a nonempty durable fitId without control characters or surrounding spaces")
	}
	if choice.Action != "new" && choice.Action != "match" {
		return errors.New("choose action new or match")
	}
	if r.resolution != "" && id != r.resolution {
		return errors.New("this source row already identifies another posting")
	}
	if r.SavedFITID != "" {
		return nil
	}
	if choice.CandidateVersion != r.CandidateVersion {
		return errors.New("candidateVersion does not match current evidence; preview the statement again")
	}
	if choice.Action == "match" {
		if !slices.Contains(r.CandidateFITIDs, id) {
			return errors.New("match requires one exact candidate for this account, date, payee and signed amount")
		}
		return nil
	}
	if r.nativeID != "" && !r.RequiresNewFITID && id != r.nativeID {
		return errors.New("new must use the ID supplied by the issuer")
	}
	if _, exists := known[id]; exists {
		return errors.New("new fitId is already in use; review existing candidates")
	}
	if _, exists := corrections[id]; exists {
		return errors.New("new fitId identifies a bank correction")
	}
	return nil
}
