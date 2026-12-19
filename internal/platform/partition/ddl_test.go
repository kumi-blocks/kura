package partition

import "testing"

func TestBuildCreatePolicy(t *testing.T) {
	using, check := "(tenant_id = (current_setting('kumi.tenant_id'::text, true))::uuid)", "(tenant_id = (current_setting('kumi.tenant_id'::text, true))::uuid)"
	tests := []struct {
		name                       string
		policy                     policy
		parent, child, quotedChild string
		want                       string
	}{
		{"permissive for all", policy{name: "transactions_tenant", command: "*", permissive: true, roles: []string{"PUBLIC"}, using: &using, withCheck: &check},
			"transactions", "transactions_y2028m01", `"t_ledger"."transactions_y2028m01"`,
			`CREATE POLICY "transactions_y2028m01_tenant" ON "t_ledger"."transactions_y2028m01" AS PERMISSIVE FOR ALL TO PUBLIC USING (` + using + `) WITH CHECK (` + check + `)`},
		{"restrictive select", policy{name: "auditors", command: "r", roles: []string{"auditor", "kura_app"}, using: &using},
			"entries", "entries_y2028m01", `"entries_y2028m01"`,
			`CREATE POLICY "entries_y2028m01_auditors" ON "entries_y2028m01" AS RESTRICTIVE FOR SELECT TO auditor, kura_app USING (` + using + `)`},
		{"insert", policy{name: "writers", command: "a", permissive: true, roles: []string{"kura_app"}, withCheck: &check},
			"entries", "entries_y2028m01", `"entries_y2028m01"`,
			`CREATE POLICY "entries_y2028m01_writers" ON "entries_y2028m01" AS PERMISSIVE FOR INSERT TO kura_app WITH CHECK (` + check + `)`},
		{"update", policy{name: "writers", command: "w", permissive: true, roles: []string{"kura_app"}, using: &using, withCheck: &check},
			"entries", "entries_y2028m01", `"entries_y2028m01"`,
			`CREATE POLICY "entries_y2028m01_writers" ON "entries_y2028m01" AS PERMISSIVE FOR UPDATE TO kura_app USING (` + using + `) WITH CHECK (` + check + `)`},
		{"delete", policy{name: "writers", command: "d", permissive: true, roles: []string{"kura_app"}, using: &using},
			"entries", "entries_y2028m01", `"entries_y2028m01"`,
			`CREATE POLICY "entries_y2028m01_writers" ON "entries_y2028m01" AS PERMISSIVE FOR DELETE TO kura_app USING (` + using + `)`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildCreatePolicy(tt.policy, tt.parent, tt.child, tt.quotedChild); got != tt.want {
				t.Errorf("buildCreatePolicy =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}
