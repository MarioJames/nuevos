package usage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/server"
)

const dayFormat = "2006-01-02"

type Total struct {
	Runs         int64 `json:"runs"`
	InputTokens  int64 `json:"input_tokens"`
	CachedTokens int64 `json:"cached_tokens"`
	OutputTokens int64 `json:"output_tokens"`
}

type Day struct {
	Day          string `json:"day"`
	Runs         int64  `json:"runs"`
	InputTokens  int64  `json:"input_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type Model struct {
	Model        string `json:"model"`
	Runs         int64  `json:"runs"`
	InputTokens  int64  `json:"input_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type Agent struct {
	Agent        string `json:"agent"`
	Runs         int64  `json:"runs"`
	InputTokens  int64  `json:"input_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type Summary struct {
	// Scope is "own" when the numbers cover only the caller, and "all"
	// when they cover the whole tenant.
	Scope  string  `json:"scope"`
	Total  Total   `json:"total"`
	Days   []Day   `json:"days" nullable:"false"`
	Models []Model `json:"models" nullable:"false"`
	Agents []Agent `json:"agents" nullable:"false"`
}

type summaryInput struct {
	From string `query:"from" doc:"first day, YYYY-MM-DD; 30 days back when empty"`
	To   string `query:"to" doc:"last day, YYYY-MM-DD; today when empty"`
	Mine bool   `query:"mine" doc:"only the caller's own usage"`
}

func (s *Service) Routes(api *server.Group) {
	server.Handle(api, "GET /summary", "read", func(ctx context.Context, me *server.Caller, in *summaryInput) (Summary, error) {
		return s.summaryResponse(ctx, me, in)
	}, server.Owned)
}

func parseDay(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	d, err := time.Parse(dayFormat, v)
	if err != nil {
		return time.Time{}, server.Invalid("dates must be in YYYY-MM-DD form")
	}
	return d, nil
}

func (s *Service) summaryResponse(ctx context.Context, me *server.Caller, in *summaryInput) (Summary, error) {
	now := s.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	to, err := parseDay(in.To)
	if err != nil {
		return Summary{}, err
	}
	if to.IsZero() {
		to = today
	}
	from, err := parseDay(in.From)
	if err != nil {
		return Summary{}, err
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, -29)
	}
	if from.After(to) {
		return Summary{}, server.Invalid("from must not be after to")
	}
	if int(to.Sub(from)/(24*time.Hour))+1 > 366 {
		return Summary{}, server.Invalid("the range can have at most 366 days")
	}
	subject := me.Owner
	scope := "all"
	if subject != "" {
		scope = "own"
	}
	if subject == "" && in.Mine && me.Subject != "" {
		subject = me.Subject
		scope = "own"
	}
	out, err := s.summary(ctx, me.Tenant, subject, from, to)
	if err != nil {
		return Summary{}, err
	}
	out.Scope = scope
	return out, nil
}

func (s *Service) summary(ctx context.Context, tenant, subject string, from, to time.Time) (Summary, error) {
	out := Summary{Days: []Day{}, Models: []Model{}, Agents: []Agent{}}
	const where = ` FROM usage.days
		WHERE tenant = $1 AND day BETWEEN $2 AND $3 AND ($4 = '' OR subject = $4)`
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE(SUM(runs), 0)::bigint, COALESCE(SUM(input_tokens), 0)::bigint,
		COALESCE(SUM(cached_tokens), 0)::bigint, COALESCE(SUM(output_tokens), 0)::bigint`+where,
		tenant, from, to, subject).Scan(&out.Total.Runs, &out.Total.InputTokens, &out.Total.CachedTokens, &out.Total.OutputTokens); err != nil {
		return out, err
	}

	dayRows, _ := s.DB.Query(ctx, `SELECT day, SUM(runs)::bigint, SUM(input_tokens)::bigint,
		SUM(cached_tokens)::bigint, SUM(output_tokens)::bigint`+where+` GROUP BY day`, tenant, from, to, subject)
	type dayRow struct {
		Day    time.Time
		Runs   int64
		Input  int64
		Cached int64
		Output int64
	}
	days, err := pgx.CollectRows(dayRows, pgx.RowToStructByPos[dayRow])
	if err != nil {
		return out, err
	}
	byDay := make(map[string]dayRow, len(days))
	for _, d := range days {
		byDay[d.Day.Format(dayFormat)] = d
	}
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		key := d.Format(dayFormat)
		row := byDay[key]
		out.Days = append(out.Days, Day{Day: key, Runs: row.Runs, InputTokens: row.Input, CachedTokens: row.Cached, OutputTokens: row.Output})
	}

	type groupRow struct {
		Name   string
		Runs   int64
		Input  int64
		Cached int64
		Output int64
	}
	modelRows, _ := s.DB.Query(ctx, `SELECT model, SUM(runs)::bigint, SUM(input_tokens)::bigint,
		SUM(cached_tokens)::bigint, SUM(output_tokens)::bigint`+where+`
		GROUP BY model ORDER BY SUM(input_tokens + output_tokens) DESC, model ASC`, tenant, from, to, subject)
	models, err := pgx.CollectRows(modelRows, pgx.RowToStructByPos[groupRow])
	if err != nil {
		return out, err
	}
	for _, m := range models {
		out.Models = append(out.Models, Model{Model: m.Name, Runs: m.Runs, InputTokens: m.Input, CachedTokens: m.Cached, OutputTokens: m.Output})
	}

	agentRows, _ := s.DB.Query(ctx, `SELECT agent, SUM(runs)::bigint, SUM(input_tokens)::bigint,
		SUM(cached_tokens)::bigint, SUM(output_tokens)::bigint`+where+`
		GROUP BY agent ORDER BY SUM(input_tokens + output_tokens) DESC, agent ASC`, tenant, from, to, subject)
	agents, err := pgx.CollectRows(agentRows, pgx.RowToStructByPos[groupRow])
	if err != nil {
		return out, err
	}
	for _, a := range agents {
		out.Agents = append(out.Agents, Agent{Agent: a.Name, Runs: a.Runs, InputTokens: a.Input, CachedTokens: a.Cached, OutputTokens: a.Output})
	}
	return out, nil
}
