package partition

import "testing"

func TestBuildCreatePolicy(t *testing.T) {
	using, check := "(tenant_id = (current_setting('kumi.tenant_id'::text, true))::uuid)", "(tenant_id = (current_setting('kumi.tenant_id'::text, true))::uuid)"
	got := buildCreatePolicy(policy{name: "transactions_tenant", command: "*", permissive: true, roles: []string{"PUBLIC"}, using: &using, withCheck: &check},
		"transactions", "transactions_y2028m01", `"t_ledger"."transactions_y2028m01"`)
	want := `CREATE POLICY "transactions_y2028m01_tenant" ON "t_ledger"."transactions_y2028m01" AS PERMISSIVE FOR ALL TO PUBLIC USING (` + using + `) WITH CHECK (` + check + `)`
	if got != want {
		t.Errorf("buildCreatePolicy =\n%s\nwant\n%s", got, want)
	}
	got = buildCreatePolicy(policy{name: "auditors", command: "r", roles: []string{"auditor", "kura_app"}, using: &using},
		"entries", "entries_y2028m01", `"entries_y2028m01"`)
	want = `CREATE POLICY "entries_y2028m01_auditors" ON "entries_y2028m01" AS RESTRICTIVE FOR SELECT TO auditor, kura_app USING (` + using + `)`
	if got != want {
		t.Errorf("buildCreatePolicy =\n%s\nwant\n%s", got, want)
	}
}

func TestDescribePolicyCommand(t *testing.T) {
	for command, want := range map[string]string{"r": "SELECT", "a": "INSERT", "w": "UPDATE", "d": "DELETE", "*": "ALL"} {
		if got := describePolicyCommand(command); got != want {
			t.Errorf("describePolicyCommand(%q) = %q, want %q", command, got, want)
		}
	}
}
