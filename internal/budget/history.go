package budget

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

type historyInput struct {
	Month string `json:"month" jsonschema:"Month whose closing cash to explain, YYYY-MM."`
	After *int64 `json:"after_sequence,omitempty" jsonschema:"History cursor from monthly_overview or next_sequence of the previous page. Zero starts at tracking inception."`
	Since string `json:"since,omitempty" jsonschema:"Alternative to after_sequence. RFC3339 timestamp. Defaults to seven days ago."`
	Limit int    `json:"limit,omitempty" jsonschema:"Changes per page, default 25, maximum 100."`
}
type ForecastChange struct {
	Sequence  int64          `json:"sequence"`
	At        string         `json:"at"`
	Actor     string         `json:"actor"`
	ID        string         `json:"record_id"`
	Operation string         `json:"operation"`
	Before    map[string]any `json:"before,omitempty"`
	After     map[string]any `json:"after,omitempty"`
	Closing   *int64         `json:"resulting_closing_cents"`
	Impact    *int64         `json:"change_in_closing_cents"`
}
type ForecastHistory struct {
	Month         string           `json:"month"`
	TrackingSince string           `json:"history_available_since"`
	Start         *int64           `json:"starting_closing_cents"`
	End           *int64           `json:"ending_closing_cents"`
	Changes       []ForecastChange `json:"changes"`
	Next          int64            `json:"next_sequence"`
	More          bool             `json:"has_more"`
}

func historyClosing(records map[string]string, month string) (*int64, error) {
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rows := make([]planRow, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, planRow{id, record{Payload: records[id]}})
	}
	p, err := decodePlan(rows)
	if err != nil {
		return nil, err
	}
	m, err := monthSummaries(p, month, time.Time{}, 1)
	if err != nil {
		return nil, err
	}
	return m[0].Closing, nil
}

func (s budgetService) forecastHistory(ctx context.Context, i historyInput) (ForecastHistory, error) {
	if _, err := date(i.Month + "-01"); err != nil {
		return ForecastHistory{}, err
	}
	if i.After != nil && (*i.After < 0 || i.Since != "") {
		return ForecastHistory{}, errors.New("choose a nonnegative sequence or a timestamp")
	}
	if i.Limit == 0 {
		i.Limit = 25
	}
	if i.Limit < 1 || i.Limit > 100 {
		return ForecastHistory{}, errors.New("limit must be 1–100")
	}
	cutoff := time.Now().AddDate(0, 0, -7)
	if i.Since != "" {
		var err error
		cutoff, err = time.Parse(time.RFC3339Nano, i.Since)
		if err != nil {
			return ForecastHistory{}, errors.New("since must include a date, time and UTC offset")
		}
	}
	start, err := storage.Get[inception](s.tx, storage.K("start", "1"))
	if errors.Is(err, storage.ErrNotFound) {
		start.Since = time.Now().UnixMilli()
	} else if err != nil {
		return ForecastHistory{}, err
	}
	history, err := storage.Scan(s.tx, "history")
	if err != nil {
		return ForecastHistory{}, err
	}
	var seq, latest int64
	if i.After != nil {
		seq = *i.After
	}
	records := map[string]string{}
	current, err := storage.Scan(s.tx, "budget")
	if err != nil {
		return ForecastHistory{}, err
	}
	for _, row := range current {
		var v record
		if err := json.Unmarshal(row.Value, &v); err != nil {
			return ForecastHistory{}, err
		}
		records[row.Parts[0]] = v.Payload
	}
	type change struct {
		seq int64
		e   audit
	}
	var pending []change
	for _, row := range history {
		n, err := strconv.ParseInt(row.Parts[0], 10, 64)
		if err != nil {
			return ForecastHistory{}, err
		}
		latest = n
		var e audit
		if err := json.Unmarshal(row.Value, &e); err != nil {
			return ForecastHistory{}, err
		}
		if i.After == nil && e.At <= cutoff.UnixMilli() {
			seq = n
			pending = pending[:0]
		}
		if n > seq {
			pending = append(pending, change{n, e})
		}
	}
	if seq > latest {
		return ForecastHistory{}, errors.New("sequence is ahead of the saved plan")
	}
	for j := len(pending) - 1; j >= 0; j-- {
		e := pending[j].e
		if e.Old == nil {
			delete(records, e.ID)
		} else {
			records[e.ID] = *e.Old
		}
	}
	out := ForecastHistory{Month: i.Month, TrackingSince: time.UnixMilli(start.Since).UTC().Format(time.RFC3339Nano), Next: seq, Changes: []ForecastChange{}}
	out.Start, err = historyClosing(records, i.Month)
	if err != nil {
		return ForecastHistory{}, err
	}
	out.End = out.Start
	for n, item := range pending {
		if n == i.Limit {
			out.More = true
			break
		}
		c := ForecastChange{Sequence: item.seq, ID: item.e.ID, Actor: item.e.Actor}
		at, old, next := item.e.At, item.e.Old, item.e.New
		c.At = time.UnixMilli(at).UTC().Format(time.RFC3339Nano)
		c.Operation = "create"
		if old != nil {
			c.Operation = "update"
			if err = json.Unmarshal([]byte(*old), &c.Before); err != nil {
				return ForecastHistory{}, err
			}
		}
		if next == nil {
			c.Operation = "delete"
			delete(records, c.ID)
		} else {
			records[c.ID] = *next
			if err = json.Unmarshal([]byte(*next), &c.After); err != nil {
				return ForecastHistory{}, err
			}
		}
		c.Closing, err = historyClosing(records, i.Month)
		if err != nil {
			return ForecastHistory{}, err
		}
		if out.End != nil && c.Closing != nil {
			delta := *c.Closing - *out.End
			c.Impact = &delta
		}
		out.End, out.Next = c.Closing, c.Sequence
		out.Changes = append(out.Changes, c)
	}
	return out, nil
}
