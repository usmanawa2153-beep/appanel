package databases

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/usmanawa2153-beep/appanel/internal/execx"
)

// Table is one table of a database.
type Table struct {
	Name  string `json:"name"`
	Rows  int64  `json:"rows"` // an estimate for big tables
	Bytes int64  `json:"bytes"`
}

// Result is a table of values. A nil cell is SQL NULL.
type Result struct {
	Columns   []string    `json:"columns"`
	Rows      [][]*string `json:"rows"`
	Truncated bool        `json:"truncated,omitempty"`
	Total     int64       `json:"total,omitempty"`
	Note      string      `json:"note,omitempty"`
}

// MaxRows is the most rows a result ever holds.
const MaxRows = 500

// pageSize is how many rows the table viewer shows at once.
const pageSize = 50

// checkDB makes sure db is one of the user databases (never a system one).
func (m *Manager) checkDB(ctx context.Context, engine, db string) error {
	if !ValidEngine(engine) {
		return errors.New("unknown engine")
	}
	if err := ValidateName(db); err != nil {
		return err
	}
	dbs, err := m.List(ctx, engine)
	if err != nil {
		return err
	}
	for _, d := range dbs {
		if d.Name == db {
			return nil
		}
	}
	return ErrNoDatabase
}

// ErrNoDatabase is returned for a database that does not exist.
var ErrNoDatabase = errors.New("that database does not exist")

// run executes one statement against db and returns the raw output.
func (m *Manager) run(ctx context.Context, engine, db, stmt string) (string, error) {
	if engine == Postgres {
		return m.Runner.RunInput(ctx, stmt, "runuser", "-u", "postgres", "--", "psql", "-X", "-q", "--csv", "-d", db, "-v", "ON_ERROR_STOP=1")
	}
	return m.Runner.RunInput(ctx, stmt, "mysql", "-B", "-D", db)
}

// quoteIdent quotes a table name for the engine.
func quoteIdent(engine, n string) string {
	if engine == Postgres {
		return `"` + strings.ReplaceAll(n, `"`, `""`) + `"`
	}
	return "`" + strings.ReplaceAll(n, "`", "``") + "`"
}

// Tables lists the tables of a database.
func (m *Manager) Tables(ctx context.Context, engine, db string) ([]Table, error) {
	if err := m.checkDB(ctx, engine, db); err != nil {
		return nil, err
	}
	var q string
	if engine == MySQL {
		q = "SELECT TABLE_NAME, COALESCE(TABLE_ROWS,0), COALESCE(DATA_LENGTH+INDEX_LENGTH,0) FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() ORDER BY TABLE_NAME;"
	} else {
		q = `SELECT c.relname, GREATEST(c.reltuples,0)::bigint, pg_total_relation_size(c.oid) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind IN ('r','p') ORDER BY c.relname;`
	}
	out, err := m.run(ctx, engine, db, q)
	if err != nil {
		return nil, errors.New(execx.Tail(out, 300))
	}
	res, err := parseOutput(engine, out)
	if err != nil {
		return nil, err
	}
	tables := []Table{}
	for _, r := range res.Rows {
		if len(r) < 3 || r[0] == nil {
			continue
		}
		rows, _ := strconv.ParseInt(val(r[1]), 10, 64)
		size, _ := strconv.ParseInt(val(r[2]), 10, 64)
		tables = append(tables, Table{Name: *r[0], Rows: rows, Bytes: size})
	}
	return tables, nil
}

func val(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Browse returns one page (1-based) of a table.
func (m *Manager) Browse(ctx context.Context, engine, db, table string, page int) (Result, error) {
	tables, err := m.Tables(ctx, engine, db)
	if err != nil {
		return Result{}, err
	}
	var t *Table
	for i := range tables {
		if tables[i].Name == table {
			t = &tables[i]
		}
	}
	if t == nil {
		return Result{}, errors.New("that table does not exist")
	}
	if page < 1 {
		page = 1
	}
	if page > 1_000_000 {
		page = 1_000_000
	}
	q := fmt.Sprintf("SELECT * FROM %s LIMIT %d OFFSET %d;", quoteIdent(engine, table), pageSize, (page-1)*pageSize)
	out, err := m.run(ctx, engine, db, q)
	if err != nil {
		return Result{}, errors.New(execx.Tail(out, 400))
	}
	res, err := parseOutput(engine, out)
	if err != nil {
		return Result{}, err
	}
	res.Total = t.Rows
	return res, nil
}

var limitRe = regexp.MustCompile(`(?i)\blimit\b`)

// Query runs one statement typed by the admin.
func (m *Manager) Query(ctx context.Context, engine, db, stmt string) (Result, error) {
	if err := m.checkDB(ctx, engine, db); err != nil {
		return Result{}, err
	}
	stmt = strings.TrimSpace(stmt)
	stmt = strings.TrimSpace(strings.TrimSuffix(stmt, ";"))
	if stmt == "" {
		return Result{}, errors.New("type a statement first")
	}
	if len(stmt) > 20000 {
		return Result{}, errors.New("that statement is too long")
	}
	if strings.Contains(stmt, ";") {
		return Result{}, errors.New("run one statement at a time (no ; inside)")
	}
	if strings.HasPrefix(strings.ToLower(stmt), "select") && !limitRe.MatchString(stmt) {
		stmt += fmt.Sprintf(" LIMIT %d", MaxRows+1)
	}
	out, err := m.run(ctx, engine, db, stmt+";")
	if err != nil {
		return Result{}, errors.New(execx.Tail(out, 600))
	}
	res, err := parseOutput(engine, out)
	if err != nil {
		return Result{}, err
	}
	if len(res.Columns) == 0 {
		res.Note = "Done. The statement ran and returned no rows."
	}
	return res, nil
}

// parseOutput turns CLI output into a Result.
func parseOutput(engine, out string) (Result, error) {
	res := Result{Columns: []string{}, Rows: [][]*string{}}
	out = strings.TrimRight(out, "\r\n")
	if strings.TrimSpace(out) == "" {
		return res, nil
	}
	if engine == Postgres {
		recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
		if err != nil || len(recs) == 0 {
			return res, errors.New("could not read the result")
		}
		res.Columns = recs[0]
		for _, rec := range recs[1:] {
			row := make([]*string, len(rec))
			for i := range rec {
				v := rec[i]
				row[i] = &v // psql prints NULL as an empty value, so it cannot be told from ''
			}
			res.Rows = append(res.Rows, row)
		}
	} else {
		lines := strings.Split(out, "\n")
		res.Columns = strings.Split(lines[0], "\t")
		for _, ln := range lines[1:] {
			f := strings.Split(ln, "\t")
			row := make([]*string, len(f))
			for i, v := range f {
				if v == "NULL" {
					continue
				}
				v = unescapeMySQL(v)
				row[i] = &v
			}
			res.Rows = append(res.Rows, row)
		}
	}
	if len(res.Rows) > MaxRows {
		res.Rows, res.Truncated = res.Rows[:MaxRows], true
	}
	return res, nil
}

var mysqlUnescape = strings.NewReplacer(`\t`, "\t", `\n`, "\n", `\\`, `\`, `\0`, "\x00")

func unescapeMySQL(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	return mysqlUnescape.Replace(s)
}
