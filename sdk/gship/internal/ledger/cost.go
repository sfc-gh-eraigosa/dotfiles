package ledger

import (
	"fmt"
	"sort"
)

// Spend is a usage total.
type Spend struct {
	TokensIn  int64   `json:"tokens_in"`
	TokensOut int64   `json:"tokens_out"`
	USD       float64 `json:"usd"`
	Calls     int     `json:"calls"`
}

func (s *Spend) add(e Event) {
	if e.TokensIn == 0 && e.TokensOut == 0 && e.USD == 0 {
		return
	}
	s.TokensIn += e.TokensIn
	s.TokensOut += e.TokensOut
	s.USD += e.USD
	s.Calls++
}

// Tokens is in + out.
func (s Spend) Tokens() int64 { return s.TokensIn + s.TokensOut }

// Budget is the config's cap.
type Budget struct {
	USD    float64 `json:"usd,omitempty"`
	Tokens int64   `json:"tokens,omitempty"`
	Warn   float64 `json:"warn"`
	Stop   float64 `json:"stop"`
}

// Cost is `gship cost` for one run or all.
type Cost struct {
	Runs     []string         `json:"runs"`
	Total    Spend            `json:"total"`
	PerStage map[string]Spend `json:"per_stage"`
	PerModel map[string]Spend `json:"per_model"`
	Budget   *BudgetState     `json:"budget,omitempty"`
	Tuning   []string         `json:"tuning"`
	Table    []TuningRow      `json:"tuning_table,omitempty"`
}

// BudgetState is spend against the cap for one run.
type BudgetState struct {
	Used   float64 `json:"used"` // fraction of the cap
	By     string  `json:"by"`   // usd | tokens
	Status string  `json:"status"`
}

// ErrBudget means the stop threshold is reached: stop and ask.
var ErrBudget = fmt.Errorf("budget reached: stop and ask the human")

// CostOf aggregates the given runs; budget applies when there is one run.
func (l Ledger) CostOf(ids []string, b Budget) (*Cost, error) {
	c := &Cost{Runs: ids, PerStage: map[string]Spend{}, PerModel: map[string]Spend{}, Tuning: []string{}}
	for _, id := range ids {
		evs, err := l.Events(id)
		if err != nil {
			return nil, err
		}
		for _, e := range evs {
			if e.TokensIn == 0 && e.TokensOut == 0 && e.USD == 0 {
				continue
			}
			c.Total.add(e)
			if e.Stage != "" {
				s := c.PerStage[e.Stage]
				s.add(e)
				c.PerStage[e.Stage] = s
			}
			if e.Model != "" {
				s := c.PerModel[e.Model]
				s.add(e)
				c.PerModel[e.Model] = s
			}
		}
	}
	if len(ids) == 1 && (b.USD > 0 || b.Tokens > 0) {
		bs := &BudgetState{}
		// With both caps set, the one nearer its limit decides.
		if b.USD > 0 {
			bs.By, bs.Used = "usd", c.Total.USD/b.USD
		}
		if b.Tokens > 0 {
			if u := float64(c.Total.Tokens()) / float64(b.Tokens); bs.By == "" || u > bs.Used {
				bs.By, bs.Used = "tokens", u
			}
		}
		switch {
		case b.Stop > 0 && bs.Used >= b.Stop:
			bs.Status = "stop"
		case b.Warn > 0 && bs.Used >= b.Warn:
			bs.Status = "warn"
		default:
			bs.Status = "ok"
		}
		c.Budget = bs
	}
	c.Table, c.Tuning = l.tuning()
	if c.Budget != nil && c.Budget.Status == "stop" {
		return c, ErrBudget
	}
	return c, nil
}

// TuningRow is one (stage, model) line of history.
type TuningRow struct {
	Stage   string  `json:"stage"`
	Model   string  `json:"model"`
	Runs    int     `json:"runs"`
	Rework  int     `json:"rework"` // runs where the stage failed or ran more than once
	AvgUSD  float64 `json:"avg_usd"`
	Escalat int     `json:"escalated_from"` // runs where this model finished after another model failed
}

// tuning reads every run's history and suggests, with the numbers shown;
// it never changes the config.
func (l Ledger) tuning() ([]TuningRow, []string) {
	type key struct{ stage, model string }
	rows := map[key]*TuningRow{}
	for _, id := range l.IDs() {
		evs, _ := l.Events(id)
		type acc struct {
			models  []string
			failed  int
			running int
			usd     float64
			final   string
			doneBy  string
			failedB []string
		}
		per := map[string]*acc{}
		for _, e := range evs {
			if e.Stage == "" {
				continue
			}
			a := per[e.Stage]
			if a == nil {
				a = &acc{}
				per[e.Stage] = a
			}
			if e.Model != "" {
				a.models = append(a.models, e.Model)
			}
			a.usd += e.USD
			switch e.State {
			case "running":
				a.running++
			case "failed":
				a.failed++
				if e.Model != "" {
					a.failedB = append(a.failedB, e.Model)
				} else if len(a.models) > 0 {
					a.failedB = append(a.failedB, a.models[len(a.models)-1])
				}
			case "done":
				a.final = "done"
				a.doneBy = e.Model
				if a.doneBy == "" && len(a.models) > 0 {
					a.doneBy = a.models[len(a.models)-1]
				}
			}
		}
		for stage, a := range per {
			if a.final != "done" || a.doneBy == "" {
				continue
			}
			k := key{stage, a.doneBy}
			r := rows[k]
			if r == nil {
				r = &TuningRow{Stage: stage, Model: a.doneBy}
				rows[k] = r
			}
			r.AvgUSD = (r.AvgUSD*float64(r.Runs) + a.usd) / float64(r.Runs+1)
			r.Runs++
			if a.failed > 0 || a.running > 1 {
				r.Rework++
			}
			for _, fm := range a.failedB {
				if fm != a.doneBy {
					r.Escalat++
					break
				}
			}
		}
	}
	var table []TuningRow
	for _, r := range rows {
		table = append(table, *r)
	}
	sort.Slice(table, func(i, j int) bool {
		if table[i].Stage != table[j].Stage {
			return table[i].Stage < table[j].Stage
		}
		return table[i].Model < table[j].Model
	})
	var tips []string
	byStage := map[string][]TuningRow{}
	for _, r := range table {
		byStage[r.Stage] = append(byStage[r.Stage], r)
	}
	stages := make([]string, 0, len(byStage))
	for s := range byStage {
		stages = append(stages, s)
	}
	sort.Strings(stages)
	for _, s := range stages {
		rs := byStage[s]
		for _, cheap := range rs {
			if cheap.Runs < 2 || cheap.Rework > 0 {
				continue
			}
			for _, dear := range rs {
				if dear.Model != cheap.Model && dear.AvgUSD > cheap.AvgUSD {
					tips = append(tips, fmt.Sprintf("%s: %s passed %d/%d runs with no rework at $%.2f avg, vs %s at $%.2f avg over %d runs; consider %s for %s",
						s, cheap.Model, cheap.Runs, cheap.Runs, cheap.AvgUSD, dear.Model, dear.AvgUSD, dear.Runs, cheap.Model, s))
				}
			}
		}
		for _, r := range rs {
			if r.Escalat > 0 {
				tips = append(tips, fmt.Sprintf("%s: finished on %s after another model failed in %d of %d runs; consider starting %s on %s",
					s, r.Model, r.Escalat, r.Runs, s, r.Model))
			}
		}
	}
	return table, tips
}
