package storage

import (
	"encoding/json"
	"errors"
	"fmt"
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
	if ok, err := Exists(r, K("scenario", "default")); err != nil || ok {
		return "default", err
	}
	rows, err := r.Scan("v1/scenario", ScanOptions{Limit: 2})
	if err != nil {
		return "", err
	}
	switch len(rows) {
	case 0:
		return "default", nil
	case 1:
		return rows[0].Parts[0], nil
	default:
		return "", errors.New("multiple scenarios available; use -plan ID (planfi data list shows IDs)")
	}
}
func Read(r Reader, id string) (Scenario, error) {
	s := Scenario{ID: id}
	h, err := Get[ScenarioHeader](r, K("scenario", id))
	if err != nil {
		return s, err
	}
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
		return errors.New("scenario changed during edit; reopen it and retry")
	}
	h.Revision++
	h.CashSource = nil
	if s.CashSource != "" {
		h.CashSource = &s.CashSource
	}
	if err := Put(w, key, h); err != nil {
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
	if source == "" && h.CashSource == nil {
		return nil
	}
	h.Revision++
	if source == "" {
		h.CashSource = nil
	} else {
		h.CashSource = &source
	}
	return Put(w, key, h)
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
