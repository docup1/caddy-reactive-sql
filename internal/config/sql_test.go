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
func TestValidateParamRequiresSupportedTypeAndSource(t *testing.T) {
	if err := ValidateParam("body.name", "text", false); err != nil {
		t.Fatal(err)
	}
	if err := ValidateParam("body.name", "unknown", false); err == nil {
		t.Fatal("unknown SQL type accepted")
	}
	if err := ValidateParam("client.name", "text", false); err == nil {
		t.Fatal("invalid parameter source accepted")
	}
}
