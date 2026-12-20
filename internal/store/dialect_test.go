package store

import "testing"

func TestRebind(t *testing.T) {
	for in, want := range map[string]string{
		`a = ? AND b = ? AND c = ?`:           `a = $1 AND b = $2 AND c = $3`,
		`?1 = '' OR x = ?1 AND y = ?2`:        `$1 = '' OR x = $1 AND y = $2`,
		`instr(lower(key), lower(?1))`:        `strpos(lower(key), lower($1))`,
		`x = '?' AND y = ? AND z = 'it''s ?'`: `x = '?' AND y = $1 AND z = 'it''s ?'`,
		`?10 AND ?2`:                          `$10 AND $2`,
	} {
		if got := postgres.q(in); got != want {
			t.Errorf("postgres.q(%q)\n got %q\nwant %q", in, got, want)
		}
		if got := sqlite.q(in); got != in {
			t.Errorf("sqlite.q changed %q to %q", in, got)
		}
	}
	for key := range sqlite.stmts {
		if postgres.stmts[key] == "" {
			t.Errorf("postgres has no statement %s", key)
		}
	}
}
