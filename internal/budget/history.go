package budget

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

func (s store) edit(ctx context.Context, query string, args ...any) (result, error) {
	results, err := s.batch(ctx, false, [][]any{append([]any{query}, args...), {"UPDATE plan_history SET actor=?, at_ms=max(?,coalesce((SELECT at_ms FROM plan_history ORDER BY seq DESC LIMIT 1 OFFSET 1),(SELECT since_ms FROM history_start))) WHERE seq=(SELECT max(seq) FROM plan_history) AND changes()=1", "local", time.Now().UnixMilli()}})
	if err != nil {
		return result{}, err
	}
	return results[0], nil
}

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
	rows := make([][]json.RawMessage, 0, len(ids))
	for _, id := range ids {
		key, _ := json.Marshal(id)
		payload, _ := json.Marshal(records[id])
		rows = append(rows, []json.RawMessage{key, json.RawMessage(`""`), payload})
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
	// Read the boundary, records at that boundary, and the next page atomically.
	// For a changed record its first subsequent OLD value is its boundary value.
	boundary := "(SELECT coalesce(max(seq),0) FROM plan_history WHERE at_ms<=?)"
	var arg any = cutoff.UnixMilli()
	if i.After != nil {
		boundary = "?"
		arg = *i.After
	}
	startSQL := `WITH later AS (SELECT id,min(seq) AS first FROM plan_history WHERE seq>` + boundary + ` GROUP BY id)
	SELECT id,payload FROM plan WHERE id NOT IN (SELECT id FROM later)
	UNION ALL SELECT h.id,h.old_payload FROM later JOIN plan_history h ON h.seq=later.first WHERE h.old_payload IS NOT NULL`
	res, err := s.batch(ctx, true, [][]any{
		{"SELECT since_ms," + boundary + ",(SELECT coalesce(max(seq),0) FROM plan_history) FROM history_start", arg},
		{startSQL, arg},
		{"SELECT seq,at_ms,actor,id,old_payload,new_payload FROM plan_history WHERE seq>" + boundary + " ORDER BY seq LIMIT ?", arg, i.Limit + 1},
	})
	if err != nil {
		return ForecastHistory{}, err
	}
	var start, seq, latest int64
	meta := res[0].Values
	if len(meta) != 1 || len(meta[0]) != 3 || json.Unmarshal(meta[0][0], &start) != nil || json.Unmarshal(meta[0][1], &seq) != nil || json.Unmarshal(meta[0][2], &latest) != nil {
		return ForecastHistory{}, errDatabase
	}
	if seq > latest {
		return ForecastHistory{}, errors.New("sequence is ahead of the saved plan")
	}
	out := ForecastHistory{Month: i.Month, TrackingSince: time.UnixMilli(start).UTC().Format(time.RFC3339Nano), Next: seq, Changes: []ForecastChange{}}
	records := map[string]string{}
	for _, row := range res[1].Values {
		var id, data string
		if len(row) != 2 || json.Unmarshal(row[0], &id) != nil || json.Unmarshal(row[1], &data) != nil {
			return ForecastHistory{}, errDatabase
		}
		records[id] = data
	}
	out.Start, err = historyClosing(records, i.Month)
	if err != nil {
		return ForecastHistory{}, err
	}
	out.End = out.Start
	for n, row := range res[2].Values {
		if n == i.Limit {
			out.More = true
			break
		}
		var c ForecastChange
		var at int64
		var old, next *string
		if len(row) != 6 || json.Unmarshal(row[0], &c.Sequence) != nil || json.Unmarshal(row[1], &at) != nil || json.Unmarshal(row[2], &c.Actor) != nil || json.Unmarshal(row[3], &c.ID) != nil || json.Unmarshal(row[4], &old) != nil || json.Unmarshal(row[5], &next) != nil {
			return ForecastHistory{}, errDatabase
		}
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
