package config

import "testing"

func TestValidateSQLRejectsTransactionControlAndSessionChanges(t *testing.T) {
	for _, query := range []string{"BEGIN", "SET ROLE app", "SELECT set_config('app.user', '42', false)", "SELECT pg_advisory_lock(42)", "LISTEN updates", "CREATE TEMP TABLE private_state (value text)", "SELECT 1; DELETE FROM projects"} {
		if err := ValidateSQL(query); err == nil {
			t.Errorf("accepted forbidden SQL %q", query)
		}
	}
}
func TestValidateSQLAllowsOneStatementWithSemicolonsInLiterals(t *testing.T) {
	for _, query := range []string{"SELECT ';' AS value;", "SELECT $$first;second$$", "WITH x AS (SELECT 1) SELECT * FROM x -- ; not another statement"} {
		if err := ValidateSQL(query); err != nil {
			t.Errorf("rejected valid SQL %q: %v", query, err)
		}
	}
}

func TestValidateReadOnlySQLRejectsMutatingStatementsAndCTEs(t *testing.T) {
	for _, query := range []string{"INSERT INTO t VALUES (1)", "WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x", "SELECT 1; UPDATE t SET n = 2", "PRAGMA user_version"} {
		if err := ValidateReadOnlySQL(query); err == nil {
			t.Errorf("accepted non-read-only SQL %q", query)
		}
	}
	for _, query := range []string{"SELECT 1", "WITH x AS (SELECT 1) SELECT * FROM x", "VALUES (1)"} {
		if err := ValidateReadOnlySQL(query); err != nil {
			t.Errorf("rejected read-only SQL %q: %v", query, err)
		}
	}
}
