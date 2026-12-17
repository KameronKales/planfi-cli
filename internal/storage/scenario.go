package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Scenario struct {
	ID, CashSource string
	Revision       int64
	Input          json.RawMessage
}
type ScenarioHeader struct {
	Name       string  `json:"name"`
	Revision   int64   `json:"revision"`
	CashSource *string `json:"budget_cash_source"`
	ArchivedAt *string `json:"archived_at"`
}
type assumption struct {
	Value string `json:"value"`
}
type account struct {
	Value string `json:"assumptions"`
}

func Resolve(r Reader, id string) (string, error) {
	if id != "" {
		return id, nil
	}
	if header, err := Get[ScenarioHeader](r, K("scenario", "default")); err == nil && header.ArchivedAt == nil {
		return "default", nil
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	rows, err := ScenarioHeaders(r, false)
	if err != nil {
		return "", err
	}
	switch len(rows) {
	case 0:
		return "default", nil
	case 1:
		return rows[0].ID, nil
	default:
		return "", errors.New("multiple scenarios available; use -plan ID (planfi data list shows IDs)")
	}
}

type NamedScenarioHeader struct {
	ID string
	ScenarioHeader
}

func ScenarioHeaders(r Reader, includeArchived bool) ([]NamedScenarioHeader, error) {
	rows, err := Scan(r, "scenario")
	if err != nil {
		return nil, err
	}
	result := make([]NamedScenarioHeader, 0, len(rows))
	for _, row := range rows {
		var h ScenarioHeader
		if err := json.Unmarshal(row.Value, &h); err != nil {
			return nil, err
		}
		if includeArchived || h.ArchivedAt == nil {
			result = append(result, NamedScenarioHeader{row.Parts[0], h})
		}
	}
	return result, nil
}

// ErrScenarioArchived identifies an existing read-only scenario no longer available to active operations.
var ErrScenarioArchived = fmt.Errorf("%w: scenario is archived", ErrNotFound)

func Read(r Reader, id string) (Scenario, error) {
	h, err := Get[ScenarioHeader](r, K("scenario", id))
	if err != nil {
		return Scenario{ID: id}, err
	}
	if h.ArchivedAt != nil {
		return Scenario{ID: id}, fmt.Errorf("%w: %q", ErrScenarioArchived, id)
	}
	return ReadWithHeader(r, id, h)
}

// ReadWithHeader also supports inspection of archived inputs in the same snapshot.
func ReadWithHeader(r Reader, id string, h ScenarioHeader) (Scenario, error) {
	s := Scenario{ID: id}
	var err error
	s.Revision = h.Revision
	if h.CashSource != nil {
		s.CashSource = *h.CashSource
	}
	fields := map[string]json.RawMessage{}
	for _, bucket := range []string{"assumption", "account"} {
		rows, err := Scan(r, bucket, id)
		if err != nil {
			return s, err
		}
		for _, row := range rows {
			var v string
			if bucket == "account" {
				var a account
				err = json.Unmarshal(row.Value, &a)
				v = a.Value
			} else {
				var a assumption
				err = json.Unmarshal(row.Value, &a)
				v = a.Value
			}
			if err != nil {
				return s, err
			}
			fields[row.Parts[1]] = json.RawMessage(v)
		}
	}
	s.Input, err = json.Marshal(fields)
	return s, err
}

var ErrRevisionConflict = errors.New("record changed or already exists; read its current revision and retry")

var ErrScenarioExists = errors.New("scenario already exists")

func Write(w Writer, s Scenario, name string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(s.Input, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("expected a plan object")
	}
	key := K("scenario", s.ID)
	h, err := Get[ScenarioHeader](w, key)
	var priorHeader *ScenarioHeader
	if s.Revision == 0 {
		if err == nil {
			return fmt.Errorf("%w: %q", ErrScenarioExists, s.ID)
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		h.Name = name
	} else if err != nil {
		return err
	} else if h.Revision != s.Revision {
		return fmt.Errorf("%w: scenario %q", ErrRevisionConflict, s.ID)
	} else if h.ArchivedAt != nil {
		return fmt.Errorf("%w: %q", ErrScenarioArchived, s.ID)
	} else {
		prev := h
		priorHeader = &prev
	}
	h.Revision++
	h.CashSource = nil
	if s.CashSource != "" {
		cashSource := s.CashSource
		h.CashSource = &cashSource
	}
	compactedFields := make(map[string]json.RawMessage, len(fields))
	for field, v := range fields {
		compacted, err := compactJSONBytes(v)
		if err != nil {
			return err
		}
		compactedFields[field] = compacted
	}
	inputJSON, err := marshalNoEscapeHTML(compactedFields)
	if err != nil {
		return err
	}
	payloadBytes, err := marshalNoEscapeHTML(ScenarioRevisionPayload{
		Name:       h.Name,
		CashSource: h.CashSource,
		ArchivedAt: h.ArchivedAt,
		Input:      json.RawMessage(inputJSON),
	})
	if err != nil {
		return err
	}
	currentBytes, err := json.Marshal(h)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var seedPrior func(tx Writer) error
	if priorHeader != nil {
		prev := *priorHeader
		seedPrior = func(tx Writer) error {
			return SeedPriorScenario(tx, s.ID, prev)
		}
	}
	if err := WriteDual(w, DualWriteRequest{
		CurrentCollection:  "v1/scenario",
		RevisionCollection: "v1/scenario_rev",
		EntityParts:        []string{s.ID},
		CurrentValue:       currentBytes,
		SchemaVersion:      1,
		Revision:           h.Revision,
		EffectiveAt:        now.Format("2006-01-02"),
		RecordedAt:         now,
		Payload:            payloadBytes,
		SeedPrior:          seedPrior,
	}); err != nil {
		return err
	}
	for _, bucket := range []string{"account", "assumption"} {
		if s.Revision > 0 {
			rows, err := Scan(w, bucket, s.ID)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if _, ok := fields[row.Parts[1]]; !ok {
					if err := w.Delete(K(bucket, row.Parts...)); err != nil {
						return err
					}
				}
			}
		}
	}
	for field, v := range fields {
		if field == "stocks" || field == "cash" {
			err = Put(w, K("account", s.ID, field), account{string(v)})
		} else {
			err = Put(w, K("assumption", s.ID, field), assumption{string(v)})
		}
		if err != nil {
			return err
		}
	}
	return nil
}
func Link(w Writer, id, source string) error {
	key := K("scenario", id)
	h, err := Get[ScenarioHeader](w, key)
	if err != nil {
		return err
	}
	if h.ArchivedAt != nil {
		return fmt.Errorf("%w: %q", ErrScenarioArchived, id)
	}
	if source == "" && h.CashSource == nil {
		return nil
	}
	prior := h
	inputJSON, err := ScenarioInputJSON(w, id)
	if err != nil {
		return err
	}
	h.Revision++
	if source == "" {
		h.CashSource = nil
	} else {
		src := source
		h.CashSource = &src
	}
	payloadBytes, err := marshalNoEscapeHTML(ScenarioRevisionPayload{
		Name:       h.Name,
		CashSource: h.CashSource,
		ArchivedAt: h.ArchivedAt,
		Input:      inputJSON,
	})
	if err != nil {
		return err
	}
	currentBytes, err := json.Marshal(h)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	return WriteDual(w, DualWriteRequest{
		CurrentCollection:  "v1/scenario",
		RevisionCollection: "v1/scenario_rev",
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      1,
		Revision:           h.Revision,
		EffectiveAt:        now.Format("2006-01-02"),
		RecordedAt:         now,
		Payload:            payloadBytes,
		SeedPrior: func(tx Writer) error {
			return SeedPriorScenario(tx, id, prior)
		},
	})
}

type Quote struct {
	Price  float64 `json:"price_usd"`
	AsOf   *string `json:"as_of"`
	Source string  `json:"source"`
}
type Reference struct {
	Provider string `json:"provider"`
	Loaded   string `json:"loaded_at"`
	Payload  []byte `json:"payload"`
}
type Dataset struct {
	Payload []byte `json:"payload"`
}
type SavedReview struct {
	Digest string `json:"history_digest"`
	Report []byte `json:"report"`
}
type Statement struct {
	JSON string `json:"statement_json"`
}
type Original struct {
	Data []byte `json:"original"`
}
