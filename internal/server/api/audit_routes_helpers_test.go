package api

import (
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/store"
)

// auditedTables are the rows of every non-empty table but the sessions, which
// each request renews. Empty tables are skipped after a single batched EXISTS
// probe and compare equal as "".
func auditedTables(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	sqlDB, err := st.DB().DB()
	if err != nil {
		t.Fatal(err)
	}
	nameRows, err := sqlDB.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT IN ('management_sessions', 'sqlite_sequence')`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for nameRows.Next() {
		var name string
		if err := nameRows.Scan(&name); err != nil {
			_ = nameRows.Close()
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := nameRows.Err(); err != nil {
		_ = nameRows.Close()
		t.Fatal(err)
	}
	_ = nameRows.Close()

	const chunkSize = 200
	var nonEmpty []string
	for i := 0; i < len(names); i += chunkSize {
		end := min(i+chunkSize, len(names))
		parts := make([]string, 0, end-i)
		for _, name := range names[i:end] {
			escaped := strings.ReplaceAll(name, "'", "''")
			quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
			parts = append(parts, fmt.Sprintf("SELECT '%s' WHERE EXISTS(SELECT 1 FROM %s)", escaped, quoted))
		}
		rows, err := sqlDB.Query(strings.Join(parts, " UNION ALL "))
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			nonEmpty = append(nonEmpty, name)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		_ = rows.Close()
	}

	out := make(map[string]string, len(names))
	for _, name := range names {
		out[name] = ""
	}
	for _, name := range nonEmpty {
		quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		rows, err := sqlDB.Query(`SELECT * FROM ` + quoted)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		var sb strings.Builder
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			for i, v := range vals {
				if i > 0 {
					sb.WriteByte('\x1f')
				}
				switch x := v.(type) {
				case nil:
					sb.WriteString("<nil>")
				case []byte:
					sb.WriteString("b:")
					sb.WriteString(hex.EncodeToString(x))
				default:
					fmt.Fprintf(&sb, "%T:%v", x, x)
				}
			}
			sb.WriteByte('\x1e')
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		_ = rows.Close()
		out[name] = sb.String()
	}
	return out
}

// auditRows are the stored events, oldest first, each column as text. NULL is
// empty; a BLOB is its bytes and their hexadecimal form.
func auditRows(t *testing.T, st *store.Store) []map[string]string {
	t.Helper()
	var raw []map[string]any
	if err := st.DB().Table("audit_events").Order("id").Find(&raw).Error; err != nil {
		t.Fatal(err)
	}
	rows := make([]map[string]string, 0, len(raw))
	for _, columns := range raw {
		row := map[string]string{}
		for name, value := range columns {
			switch v := value.(type) {
			case nil:
				row[name] = ""
			case []byte:
				row[name] = string(v) + hex.EncodeToString(v)
			default:
				row[name] = fmt.Sprint(v)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// auditEventProblems is what is wrong with the events one write left, which
// must be a single one with the columns of want.
func auditEventProblems(rows []map[string]string, want map[string]string) []string {
	var problems []string
	if len(rows) != 1 {
		problems = append(problems, fmt.Sprintf("the write left %d events, want 1: %v", len(rows), rows))
	}
	for _, row := range rows {
		for column, value := range want {
			if got, ok := row[column]; !ok || got != value {
				problems = append(problems, fmt.Sprintf("%s = %q, want %q", column, got, value))
			}
		}
		if row["request_id"] == "" {
			problems = append(problems, "the event has no request id")
		}
		for column, value := range row {
			if strings.Contains(value, auditSentinel) || strings.Contains(value, hex.EncodeToString([]byte(auditSentinel))) {
				problems = append(problems, fmt.Sprintf("%s holds a part of the request: %q", column, value))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

// expectProblem fails unless one of problems contains want.
func expectProblem(t *testing.T, problems []string, want string) {
	t.Helper()
	if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) }) {
		t.Errorf("problems = %q, want one with %q", problems, want)
	}
}
