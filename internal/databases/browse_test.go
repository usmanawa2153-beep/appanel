package databases

import (
	"context"
	"strings"
	"testing"
)

// browseFake answers the list, table and data queries.
type browseFake struct {
	fake
	tables string
	data   string
}

func (b *browseFake) RunInput(ctx context.Context, in, name string, args ...string) (string, error) {
	switch {
	case strings.Contains(in, "SCHEMATA") || strings.Contains(in, "pg_database"):
		return b.list, nil
	case strings.Contains(in, "information_schema.TABLES") || strings.Contains(in, "pg_class"):
		b.calls = append(b.calls, name+" "+strings.Join(args, " "))
		return b.tables, nil
	}
	b.calls = append(b.calls, name+" "+strings.Join(args, " "))
	b.stdin = append(b.stdin, in)
	return b.data, nil
}

func TestBrowseMySQL(t *testing.T) {
	f := &browseFake{fake: fake{list: "shop\t100\n"}, tables: "TABLE_NAME\tTABLE_ROWS\tx\nusers\t2\t16384\norders\t0\t0\n",
		data: "id\tname\tbio\n1\tAnn\tline1\\nline2\n2\tNULL\ttab\\there\n"}
	m := &Manager{Runner: f, LookPath: func(string) (string, error) { return "/x", nil }}
	ctx := context.Background()
	tabs, err := m.Tables(ctx, MySQL, "shop")
	if err != nil || len(tabs) != 2 || tabs[0].Name != "users" || tabs[0].Rows != 2 || tabs[0].Bytes != 16384 {
		t.Fatalf("%+v %v", tabs, err)
	}
	r, err := m.Browse(ctx, MySQL, "shop", "users", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Columns) != 3 || len(r.Rows) != 2 || r.Total != 2 {
		t.Fatalf("%+v", r)
	}
	if *r.Rows[0][2] != "line1\nline2" || r.Rows[1][1] != nil || *r.Rows[1][2] != "tab\there" {
		t.Errorf("values: %v %v", *r.Rows[0][2], r.Rows[1])
	}
	if got := f.stdin[len(f.stdin)-1]; got != "SELECT * FROM `users` LIMIT 50 OFFSET 100;" {
		t.Errorf("query %q", got)
	}
	if _, err := m.Browse(ctx, MySQL, "shop", "users`; DROP TABLE x;--", 1); err == nil {
		t.Error("an unknown table name must be refused, not quoted into SQL")
	}
	if _, err := m.Tables(ctx, MySQL, "mysql"); err == nil {
		t.Error("system databases are off limits")
	}
	if _, err := m.Tables(ctx, MySQL, "ghost"); err != ErrNoDatabase {
		t.Errorf("missing database: %v", err)
	}
}

func TestQueryRules(t *testing.T) {
	f := &browseFake{fake: fake{list: "shop\t100\n"}, data: "n\n1\n"}
	m := &Manager{Runner: f, LookPath: func(string) (string, error) { return "/x", nil }}
	ctx := context.Background()
	if _, err := m.Query(ctx, MySQL, "shop", "SELECT 1; DROP TABLE users"); err == nil {
		t.Error("two statements must be refused")
	}
	if _, err := m.Query(ctx, MySQL, "shop", "  "); err == nil {
		t.Error("empty statement")
	}
	if _, err := m.Query(ctx, MySQL, "shop", "select * from users;"); err != nil {
		t.Fatal(err)
	}
	if got := f.stdin[len(f.stdin)-1]; got != "select * from users LIMIT 501;" {
		t.Errorf("a LIMIT is added: %q", got)
	}
	m.Query(ctx, MySQL, "shop", "SELECT * FROM users LIMIT 5")
	if got := f.stdin[len(f.stdin)-1]; got != "SELECT * FROM users LIMIT 5;" {
		t.Errorf("own LIMIT kept: %q", got)
	}
	f.data = ""
	r, err := m.Query(ctx, MySQL, "shop", "UPDATE users SET name='x'")
	if err != nil || r.Note == "" {
		t.Errorf("no-row statement: %+v %v", r, err)
	}
	var sb strings.Builder
	sb.WriteString("id\n")
	for i := 0; i < MaxRows+20; i++ {
		sb.WriteString("1\n")
	}
	f.data = sb.String()
	r, _ = m.Query(ctx, MySQL, "shop", "SHOW TABLES")
	if !r.Truncated || len(r.Rows) != MaxRows {
		t.Errorf("rows capped: %d %v", len(r.Rows), r.Truncated)
	}
}

func TestBrowsePostgresCSV(t *testing.T) {
	f := &browseFake{fake: fake{list: "shop|100\n"}, tables: "relname,reltuples,size\nusers,5,8192\n",
		data: "id,note\n1,\"a,b\"\n2,\"say \"\"hi\"\"\"\n"}
	m := &Manager{Runner: f, LookPath: func(string) (string, error) { return "/x", nil }}
	r, err := m.Browse(context.Background(), Postgres, "shop", "users", 1)
	if err != nil || len(r.Rows) != 2 || *r.Rows[0][1] != "a,b" || *r.Rows[1][1] != `say "hi"` {
		t.Fatalf("%+v %v", r, err)
	}
	if got := f.stdin[len(f.stdin)-1]; got != `SELECT * FROM "users" LIMIT 50 OFFSET 0;` {
		t.Errorf("%q", got)
	}
	if !strings.Contains(strings.Join(f.calls, "|"), "psql -X -q --csv -d shop") {
		t.Errorf("calls %v", f.calls)
	}
}
