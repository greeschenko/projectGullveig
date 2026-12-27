package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// BotRecord is a persisted bot definition/state.
type BotRecord struct {
	ID          string
	RunID       string
	Symbol      string
	Strategy    string
	ParamsJSON  string
	Status      string
	Mode        string
	BudgetQuote float64
	BudgetBase  float64
	CreatedAt   time.Time
}

// TradeRecord is a persisted fill.
type TradeRecord struct {
	ID      int64
	RunID   string
	BotID   string
	Symbol  string
	Side    string
	Price   float64
	Qty     float64
	Fee     float64
	OrderID string
	TS      time.Time
}

// AuditRecord is one entry in the audit log.
type AuditRecord struct {
	ID     int64
	Actor  string
	Action string
	Detail string
	TS     time.Time
}

// EquityRecord is a per-bot equity snapshot over time.
type EquityRecord struct {
	ID          int64
	RunID       string
	BotID       string
	TS          time.Time
	NetWorth    float64
	Realized    float64
	RealizedNet float64
	Unrealized  float64
	Fees        float64
	Drawdown    float64
}

// DecisionRecord is a persisted agent decision.
type DecisionRecord struct {
	ID        int64
	TS        time.Time
	Summary   string
	Rationale string
	Action    string
	Agent     string
	Session   string
}

// AgentAction is a traced MCP/agent tool invocation.
type AgentAction struct {
	ID         int64
	TS         time.Time
	Agent      string
	Session    string
	DecisionID int64
	Tool       string
	Args       string
	Result     string
	Error      string
	DurationMS int64
	Mutating   bool
}

// EquityTotal is an aggregated account equity snapshot per time bucket.
type EquityTotal struct {
	Bucket      string
	TS          time.Time
	NetWorth    float64
	Realized    float64
	RealizedNet float64
	Unrealized  float64
	Fees        float64
}

// PortfolioEquity is an account-level managed portfolio snapshot in USDT.
type PortfolioEquity struct {
	ID         int64
	TS         time.Time
	Total      float64
	Quote      float64
	BaseValue  float64
	Priced     bool
	AssetsJSON string
}

// Store is a SQLite-backed persistence layer.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS bots (
	id           TEXT PRIMARY KEY,
	run_id       TEXT NOT NULL DEFAULT '',
	symbol       TEXT NOT NULL,
	strategy     TEXT NOT NULL,
	params_json  TEXT NOT NULL DEFAULT '',
	status       TEXT NOT NULL DEFAULT '',
	mode         TEXT NOT NULL DEFAULT '',
	budget_quote REAL NOT NULL DEFAULT 0,
	budget_base  REAL NOT NULL DEFAULT 0,
	created_at   TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS trades (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id   TEXT NOT NULL DEFAULT '',
	bot_id   TEXT NOT NULL,
	symbol   TEXT NOT NULL,
	side     TEXT NOT NULL,
	price    REAL NOT NULL,
	qty      REAL NOT NULL,
	fee      REAL NOT NULL DEFAULT 0,
	order_id TEXT NOT NULL DEFAULT '',
	ts       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_trades_bot ON trades(bot_id);
CREATE TABLE IF NOT EXISTS audit (
	id     INTEGER PRIMARY KEY AUTOINCREMENT,
	actor  TEXT NOT NULL,
	action TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	ts     TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS equity (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id         TEXT NOT NULL DEFAULT '',
	bot_id         TEXT NOT NULL,
	ts             TEXT NOT NULL,
	net_worth      REAL NOT NULL,
	realized       REAL NOT NULL DEFAULT 0,
	realized_net   REAL NOT NULL DEFAULT 0,
	unrealized     REAL NOT NULL DEFAULT 0,
	fees           REAL NOT NULL DEFAULT 0,
	drawdown       REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_equity_bot ON equity(bot_id);
CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS portfolio_equity (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	ts          TEXT NOT NULL,
	total       REAL NOT NULL,
	quote       REAL NOT NULL DEFAULT 0,
	base_value  REAL NOT NULL DEFAULT 0,
	priced      INTEGER NOT NULL DEFAULT 1,
	assets_json TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_portfolio_equity_ts ON portfolio_equity(ts);
CREATE TABLE IF NOT EXISTS decisions (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	ts        TEXT NOT NULL,
	summary   TEXT NOT NULL,
	rationale TEXT NOT NULL DEFAULT '',
	action    TEXT NOT NULL DEFAULT '',
	agent     TEXT NOT NULL DEFAULT '',
	session   TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS agent_actions (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	ts          TEXT NOT NULL,
	agent       TEXT NOT NULL DEFAULT '',
	session     TEXT NOT NULL DEFAULT '',
	decision_id INTEGER NOT NULL DEFAULT 0,
	tool        TEXT NOT NULL,
	args        TEXT NOT NULL DEFAULT '',
	result      TEXT NOT NULL DEFAULT '',
	error       TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	mutating    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_agent_actions_decision ON agent_actions(decision_id);
`

// Open opens (creating if needed) a SQLite database at path and ensures schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// modernc sqlite is safe with a single writer; keep it simple.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	// Lightweight migration for databases created before agent tracing columns.
	for _, stmt := range []string{
		`ALTER TABLE decisions ADD COLUMN agent TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE decisions ADD COLUMN session TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE bots ADD COLUMN run_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE trades ADD COLUMN run_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE equity ADD COLUMN run_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE equity ADD COLUMN realized_net REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE equity ADD COLUMN fees REAL NOT NULL DEFAULT 0`,
	} {
		_, _ = db.Exec(stmt)
	}
	// Best-effort backfill for legacy rows without run ids.
	for _, stmt := range []string{
		`UPDATE bots SET run_id = id WHERE run_id = ''`,
		`UPDATE trades SET run_id = bot_id WHERE run_id = ''`,
		`UPDATE equity SET run_id = bot_id WHERE run_id = ''`,
		`UPDATE equity SET realized_net = realized - fees WHERE realized_net = 0`,
	} {
		_, _ = db.Exec(stmt)
	}
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_trades_run ON trades(run_id)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_equity_run ON equity(run_id)`)
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) SaveBot(b BotRecord) error {
	if b.RunID == "" {
		b.RunID = b.ID
	}
	_, err := s.db.Exec(`
INSERT INTO bots (id, run_id, symbol, strategy, params_json, status, mode, budget_quote, budget_base, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	run_id=excluded.run_id, symbol=excluded.symbol, strategy=excluded.strategy, params_json=excluded.params_json,
	status=excluded.status, mode=excluded.mode, budget_quote=excluded.budget_quote,
	budget_base=excluded.budget_base, created_at=excluded.created_at`,
		b.ID, b.RunID, b.Symbol, b.Strategy, b.ParamsJSON, b.Status, b.Mode,
		b.BudgetQuote, b.BudgetBase, b.CreatedAt.UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) DeleteBot(id string) error {
	_, err := s.db.Exec(`DELETE FROM bots WHERE id = ?`, id)
	return err
}

// GetBot returns a bot record by id.
func (s *Store) GetBot(id string) (BotRecord, bool, error) {
	var b BotRecord
	var created string
	err := s.db.QueryRow(`SELECT id, run_id, symbol, strategy, params_json, status, mode, budget_quote, budget_base, created_at FROM bots WHERE id = ?`, id).
		Scan(&b.ID, &b.RunID, &b.Symbol, &b.Strategy, &b.ParamsJSON, &b.Status, &b.Mode, &b.BudgetQuote, &b.BudgetBase, &created)
	if err == sql.ErrNoRows {
		// Also allow lookup by run_id.
		err = s.db.QueryRow(`SELECT id, run_id, symbol, strategy, params_json, status, mode, budget_quote, budget_base, created_at FROM bots WHERE run_id = ?`, id).
			Scan(&b.ID, &b.RunID, &b.Symbol, &b.Strategy, &b.ParamsJSON, &b.Status, &b.Mode, &b.BudgetQuote, &b.BudgetBase, &created)
		if err == sql.ErrNoRows {
			return BotRecord{}, false, nil
		}
	}
	if err != nil {
		return BotRecord{}, false, err
	}
	b.CreatedAt, _ = time.Parse(time.RFC3339, created)
	return b, true, nil
}

// FirstLastEquity returns the first and last equity snapshots for a bot.
func (s *Store) FirstLastEquity(botID string) (first, last *EquityRecord, err error) {
	scan := func(order string) (*EquityRecord, error) {
		var e EquityRecord
		var ts string
		q := fmt.Sprintf(`SELECT id, bot_id, ts, net_worth, realized, unrealized, drawdown FROM equity WHERE bot_id = ? ORDER BY id %s LIMIT 1`, order)
		err := s.db.QueryRow(q, botID).Scan(&e.ID, &e.BotID, &ts, &e.NetWorth, &e.Realized, &e.Unrealized, &e.Drawdown)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		e.TS, _ = time.Parse(time.RFC3339, ts)
		return &e, nil
	}
	if first, err = scan("ASC"); err != nil {
		return nil, nil, err
	}
	if last, err = scan("DESC"); err != nil {
		return nil, nil, err
	}
	return first, last, nil
}

func (s *Store) ListBots() ([]BotRecord, error) {
	rows, err := s.db.Query(`
SELECT id, run_id, symbol, strategy, params_json, status, mode, budget_quote, budget_base, created_at
FROM bots ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []BotRecord
	for rows.Next() {
		var b BotRecord
		var created string
		if err := rows.Scan(&b.ID, &b.RunID, &b.Symbol, &b.Strategy, &b.ParamsJSON, &b.Status, &b.Mode,
			&b.BudgetQuote, &b.BudgetBase, &created); err != nil {
			return nil, err
		}
		b.CreatedAt, _ = time.Parse(time.RFC3339, created)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) SaveTrade(t TradeRecord) error {
	if t.RunID == "" {
		t.RunID = t.BotID
	}
	_, err := s.db.Exec(`
INSERT INTO trades (run_id, bot_id, symbol, side, price, qty, fee, order_id, ts)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.RunID, t.BotID, t.Symbol, t.Side, t.Price, t.Qty, t.Fee, t.OrderID, t.TS.UTC().Format(time.RFC3339),
	)
	return err
}

// RecordAudit appends an entry to the audit log.
func (s *Store) RecordAudit(actor, action, detail string, ts time.Time) error {
	_, err := s.db.Exec(`
INSERT INTO audit (actor, action, detail, ts) VALUES (?, ?, ?, ?)`,
		actor, action, detail, ts.UTC().Format(time.RFC3339),
	)
	return err
}

// ListAudit returns audit entries, most recent first (limit <= 0 = no limit).
func (s *Store) ListAudit(limit int) ([]AuditRecord, error) {
	q := `SELECT id, actor, action, detail, ts FROM audit ORDER BY id DESC`
	var args []any
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AuditRecord
	for rows.Next() {
		var a AuditRecord
		var ts string
		if err := rows.Scan(&a.ID, &a.Actor, &a.Action, &a.Detail, &ts); err != nil {
			return nil, err
		}
		a.TS, _ = time.Parse(time.RFC3339, ts)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SaveEquity(e EquityRecord) error {
	if e.RunID == "" {
		e.RunID = e.BotID
	}
	if e.RealizedNet == 0 && e.Realized != 0 {
		e.RealizedNet = e.Realized - e.Fees
	}
	_, err := s.db.Exec(`
INSERT INTO equity (run_id, bot_id, ts, net_worth, realized, realized_net, unrealized, fees, drawdown)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.RunID, e.BotID, e.TS.UTC().Format(time.RFC3339), e.NetWorth, e.Realized, e.RealizedNet, e.Unrealized, e.Fees, e.Drawdown,
	)
	return err
}

// ListEquity returns a bot's equity snapshots in chronological order, capped to
// the most recent limit entries (<=0 means all).
func (s *Store) ListEquity(botID string, limit int) ([]EquityRecord, error) {
	q := `SELECT id, run_id, bot_id, ts, net_worth, realized, realized_net, unrealized, fees, drawdown FROM equity`
	var args []any
	if botID != "" {
		q += ` WHERE bot_id = ? OR run_id = ?`
		args = append(args, botID, botID)
	}
	q += ` ORDER BY id DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []EquityRecord
	for rows.Next() {
		var e EquityRecord
		var ts string
		if err := rows.Scan(&e.ID, &e.RunID, &e.BotID, &ts, &e.NetWorth, &e.Realized, &e.RealizedNet, &e.Unrealized, &e.Fees, &e.Drawdown); err != nil {
			return nil, err
		}
		e.TS, _ = time.Parse(time.RFC3339, ts)
		out = append(out, e)
	}
	// reverse to chronological order
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// SetSetting upserts a key/value setting.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`
INSERT INTO settings (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// GetSetting returns a stored setting value.
func (s *Store) GetSetting(key string) (string, bool, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

// ListTrades returns trades for a bot (or all bots if botID is empty), most
// recent first, limited to limit (<=0 means no limit).
func (s *Store) ListTrades(botID string, limit int) ([]TradeRecord, error) {
	return s.ListTradesFilter(TradeFilter{RunID: botID, BotID: botID, Limit: limit})
}

// TradeFilter selects trades for history/API queries.
type TradeFilter struct {
	RunID  string
	BotID  string
	Symbol string
	Side   string
	From   time.Time
	To     time.Time
	Limit  int
	Offset int
}

// ListTradesFilter returns trades matching all provided filters, newest first.
func (s *Store) ListTradesFilter(f TradeFilter) ([]TradeRecord, error) {
	q := `SELECT id, run_id, bot_id, symbol, side, price, qty, fee, order_id, ts FROM trades`
	var where []string
	var args []any
	if f.RunID != "" {
		where = append(where, "(run_id = ? OR bot_id = ?)")
		args = append(args, f.RunID, f.RunID)
	}
	if f.BotID != "" {
		where = append(where, "bot_id = ?")
		args = append(args, f.BotID)
	}
	if f.Symbol != "" {
		where = append(where, "symbol = ?")
		args = append(args, f.Symbol)
	}
	if f.Side != "" {
		where = append(where, "UPPER(side) = ?")
		args = append(args, strings.ToUpper(f.Side))
	}
	if !f.From.IsZero() {
		where = append(where, "ts >= ?")
		args = append(args, f.From.UTC().Format(time.RFC3339))
	}
	if !f.To.IsZero() {
		where = append(where, "ts <= ?")
		args = append(args, f.To.UTC().Format(time.RFC3339))
	}
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC"
	if f.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, f.Limit)
		if f.Offset > 0 {
			q += " OFFSET ?"
			args = append(args, f.Offset)
		}
	} else if f.Offset > 0 {
		q += " LIMIT -1 OFFSET ?"
		args = append(args, f.Offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []TradeRecord{}
	for rows.Next() {
		var t TradeRecord
		var ts string
		if err := rows.Scan(&t.ID, &t.RunID, &t.BotID, &t.Symbol, &t.Side, &t.Price, &t.Qty, &t.Fee, &t.OrderID, &ts); err != nil {
			return nil, err
		}
		t.TS, _ = time.Parse(time.RFC3339, ts)
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveDecision persists an agent decision.
func (s *Store) SaveDecision(summary, rationale, action string, ts time.Time) error {
	_, err := s.SaveDecisionFull(summary, rationale, action, "", "", ts)
	return err
}

// SaveDecisionFull persists an agent decision with agent/session identity and
// returns its assigned id.
func (s *Store) SaveDecisionFull(summary, rationale, action, agent, session string, ts time.Time) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO decisions (ts, summary, rationale, action, agent, session) VALUES (?, ?, ?, ?, ?, ?)`,
		ts.UTC().Format(time.RFC3339), summary, rationale, action, agent, session)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetDecision returns one decision by id.
func (s *Store) GetDecision(id int64) (DecisionRecord, error) {
	var d DecisionRecord
	var ts string
	err := s.db.QueryRow(`SELECT id, ts, summary, rationale, action, agent, session FROM decisions WHERE id = ?`, id).
		Scan(&d.ID, &ts, &d.Summary, &d.Rationale, &d.Action, &d.Agent, &d.Session)
	if err != nil {
		return DecisionRecord{}, err
	}
	d.TS, _ = time.Parse(time.RFC3339, ts)
	return d, nil
}

// ListDecisions returns agent decisions, most recent first.
func (s *Store) ListDecisions(limit int) ([]DecisionRecord, error) {
	q := `SELECT id, ts, summary, rationale, action, agent, session FROM decisions ORDER BY id DESC`
	var args []any
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DecisionRecord
	for rows.Next() {
		var d DecisionRecord
		var ts string
		if err := rows.Scan(&d.ID, &ts, &d.Summary, &d.Rationale, &d.Action, &d.Agent, &d.Session); err != nil {
			return nil, err
		}
		d.TS, _ = time.Parse(time.RFC3339, ts)
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListEquityTotals returns aggregated equity per minute bucket, chronological
// order, capped to the most recent limit buckets (<=0 means all).
func (s *Store) ListEquityTotals(limit int) ([]EquityTotal, error) {
	// Take only the latest snapshot per (minute bucket, run) so multiple
	// 5-second sync snapshots inside one minute are not summed repeatedly.
	q := `SELECT bucket, SUM(net_worth), SUM(realized), SUM(realized_net), SUM(unrealized), SUM(fees)
FROM (
	SELECT substr(ts,1,16) AS bucket, net_worth, realized, realized_net, unrealized, fees,
	       ROW_NUMBER() OVER (PARTITION BY substr(ts,1,16), COALESCE(NULLIF(run_id,''), bot_id) ORDER BY id DESC) AS rn
	FROM equity
)
WHERE rn = 1
GROUP BY bucket ORDER BY bucket DESC`
	var args []any
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EquityTotal
	for rows.Next() {
		var e EquityTotal
		if err := rows.Scan(&e.Bucket, &e.NetWorth, &e.Realized, &e.RealizedNet, &e.Unrealized, &e.Fees); err != nil {
			return nil, err
		}
		if t, err := time.Parse("2006-01-02T15:04", e.Bucket); err == nil {
			e.TS = t.UTC()
		}
		out = append(out, e)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// ListEquityTotalsFilter returns equity totals in [from,to], downsampled to at
// most points entries (0/negative = no downsampling).
func (s *Store) ListEquityTotalsFilter(from, to time.Time, limit, points int) ([]EquityTotal, error) {
	where := ""
	var args []any
	if !from.IsZero() {
		where += " AND ts >= ?"
		args = append(args, from.UTC().Format(time.RFC3339))
	}
	if !to.IsZero() {
		where += " AND ts <= ?"
		args = append(args, to.UTC().Format(time.RFC3339))
	}
	q := `SELECT bucket, SUM(net_worth), SUM(realized), SUM(realized_net), SUM(unrealized), SUM(fees)
FROM (
	SELECT substr(ts,1,16) AS bucket, ts, net_worth, realized, realized_net, unrealized, fees,
	       ROW_NUMBER() OVER (PARTITION BY substr(ts,1,16), COALESCE(NULLIF(run_id,''), bot_id) ORDER BY id DESC) AS rn
	FROM equity WHERE 1=1` + where + `
)
WHERE rn = 1
GROUP BY bucket ORDER BY bucket DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EquityTotal
	for rows.Next() {
		var e EquityTotal
		if err := rows.Scan(&e.Bucket, &e.NetWorth, &e.Realized, &e.RealizedNet, &e.Unrealized, &e.Fees); err != nil {
			return nil, err
		}
		if t, err := time.Parse("2006-01-02T15:04", e.Bucket); err == nil {
			e.TS = t.UTC()
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if points > 0 && len(out) > points {
		sampled := make([]EquityTotal, 0, points)
		last := len(out) - 1
		for i := 0; i < points; i++ {
			idx := i * last / (points - 1)
			if points == 1 {
				idx = last
			}
			sampled = append(sampled, out[idx])
		}
		out = sampled
	}
	return out, nil
}

// ListEquityRange returns a bot/run equity series filtered by time range.
func (s *Store) ListEquityRange(botID string, from, to time.Time, limit int) ([]EquityRecord, error) {
	q := `SELECT id, run_id, bot_id, ts, net_worth, realized, realized_net, unrealized, fees, drawdown FROM equity WHERE 1=1`
	var args []any
	if botID != "" {
		q += ` AND (bot_id = ? OR run_id = ?)`
		args = append(args, botID, botID)
	}
	if !from.IsZero() {
		q += ` AND ts >= ?`
		args = append(args, from.UTC().Format(time.RFC3339))
	}
	if !to.IsZero() {
		q += ` AND ts <= ?`
		args = append(args, to.UTC().Format(time.RFC3339))
	}
	q += ` ORDER BY id DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EquityRecord
	for rows.Next() {
		var e EquityRecord
		var ts string
		if err := rows.Scan(&e.ID, &e.RunID, &e.BotID, &ts, &e.NetWorth, &e.Realized, &e.RealizedNet, &e.Unrealized, &e.Fees, &e.Drawdown); err != nil {
			return nil, err
		}
		e.TS, _ = time.Parse(time.RFC3339, ts)
		out = append(out, e)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// SavePortfolioEquity stores one account-level portfolio equity snapshot.
func (s *Store) SavePortfolioEquity(e PortfolioEquity) error {
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	_, err := s.db.Exec(`INSERT INTO portfolio_equity (ts, total, quote, base_value, priced, assets_json) VALUES (?, ?, ?, ?, ?, ?)`,
		e.TS.UTC().Format(time.RFC3339), e.Total, e.Quote, e.BaseValue, boolInt(e.Priced), e.AssetsJSON)
	return err
}

// ListPortfolioEquity returns portfolio snapshots in [from,to] chronologically.
// limit > 0 keeps the most recent N rows before optional even downsampling to
// points (0/negative = no downsampling).
func (s *Store) ListPortfolioEquity(from, to time.Time, limit, points int) ([]PortfolioEquity, error) {
	where := " WHERE 1=1"
	var args []any
	if !from.IsZero() {
		where += " AND ts >= ?"
		args = append(args, from.UTC().Format(time.RFC3339))
	}
	if !to.IsZero() {
		where += " AND ts <= ?"
		args = append(args, to.UTC().Format(time.RFC3339))
	}
	selects := "SELECT id, ts, total, quote, base_value, priced, assets_json FROM portfolio_equity"
	var q string
	if limit > 0 {
		q = "SELECT * FROM (" + selects + where + " ORDER BY ts DESC, id DESC LIMIT ?) ORDER BY ts ASC, id ASC"
		args = append(args, limit)
	} else {
		q = selects + where + " ORDER BY ts ASC, id ASC"
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PortfolioEquity
	for rows.Next() {
		var e PortfolioEquity
		var ts string
		var priced int
		if err := rows.Scan(&e.ID, &ts, &e.Total, &e.Quote, &e.BaseValue, &priced, &e.AssetsJSON); err != nil {
			return nil, err
		}
		e.TS, _ = time.Parse(time.RFC3339, ts)
		e.Priced = priced != 0
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if points > 0 && len(out) > points {
		sampled := make([]PortfolioEquity, 0, points)
		last := len(out) - 1
		for i := 0; i < points; i++ {
			idx := last
			if points > 1 {
				idx = i * last / (points - 1)
			}
			sampled = append(sampled, out[idx])
		}
		out = sampled
	}
	return out, nil
}

// LatestPortfolioEquity returns the newest stored snapshot, or nil if none.
func (s *Store) LatestPortfolioEquity() (*PortfolioEquity, error) {
	rows, err := s.ListPortfolioEquity(time.Time{}, time.Time{}, 1, 0)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	e := rows[0]
	return &e, nil
}

// PrunePortfolioEquity deletes snapshots older than before.
func (s *Store) PrunePortfolioEquity(before time.Time) (int64, error) {
	if before.IsZero() {
		return 0, nil
	}
	res, err := s.db.Exec(`DELETE FROM portfolio_equity WHERE ts < ?`, before.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SaveAgentAction persists a traced agent tool invocation and returns its id.
func (s *Store) SaveAgentAction(a AgentAction) (int64, error) {
	if a.TS.IsZero() {
		a.TS = time.Now().UTC()
	}
	res, err := s.db.Exec(`INSERT INTO agent_actions
(ts, agent, session, decision_id, tool, args, result, error, duration_ms, mutating)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.TS.UTC().Format(time.RFC3339), a.Agent, a.Session, a.DecisionID, a.Tool,
		a.Args, a.Result, a.Error, a.DurationMS, boolInt(a.Mutating))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ListAgentActions returns recent traced tool invocations, newest first.
// decisionID > 0 filters to actions linked to that decision.
func (s *Store) ListAgentActions(decisionID int64, limit int) ([]AgentAction, error) {
	q := `SELECT id, ts, agent, session, decision_id, tool, args, result, error, duration_ms, mutating FROM agent_actions`
	var args []any
	if decisionID > 0 {
		q += ` WHERE decision_id = ?`
		args = append(args, decisionID)
	}
	q += ` ORDER BY id DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentAction
	for rows.Next() {
		var a AgentAction
		var ts string
		var mut int
		if err := rows.Scan(&a.ID, &ts, &a.Agent, &a.Session, &a.DecisionID, &a.Tool, &a.Args, &a.Result, &a.Error, &a.DurationMS, &mut); err != nil {
			return nil, err
		}
		a.TS, _ = time.Parse(time.RFC3339, ts)
		a.Mutating = mut != 0
		out = append(out, a)
	}
	return out, rows.Err()
}
