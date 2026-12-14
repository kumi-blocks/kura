package partition

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const boundLayout = "2006-01-02 15:04:05+00"

type policy struct {
	name       string
	command    string
	permissive bool
	roles      []string
	using      *string
	withCheck  *string
}

type grant struct {
	grantee    string
	privileges []string
}

// createPartition creates one monthly partition with the RLS, policies and grants of its parent, in one transaction.
// It reports false when another runner created the partition first.
func createPartition(ctx context.Context, conn *pgx.Conn, schema, parent, name string, month time.Time) (bool, error) {
	created := false
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		quotedParent := pgx.Identifier{schema, parent}.Sanitize()
		quotedChild := pgx.Identifier{schema, name}.Sanitize()
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+lockTimeout+"'"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", quotedParent); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", quotedChild).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		statements, err := buildPartitionStatements(ctx, tx, parent, name, quotedParent, quotedChild, month)
		if err != nil {
			return err
		}
		for _, statement := range statements {
			if _, err := tx.Exec(ctx, statement); err != nil {
				return fmt.Errorf("%s: %w", statement, err)
			}
		}
		created = true
		return nil
	})
	return created, err
}

func buildPartitionStatements(ctx context.Context, tx pgx.Tx, parent, name, quotedParent, quotedChild string, month time.Time) ([]string, error) {
	policies, err := listPolicies(ctx, tx, quotedParent)
	if err != nil {
		return nil, err
	}
	grants, err := listGrants(ctx, tx, quotedParent)
	if err != nil {
		return nil, err
	}
	statements := []string{
		fmt.Sprintf("CREATE TABLE %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')",
			quotedChild, quotedParent, month.Format(boundLayout), month.AddDate(0, 1, 0).Format(boundLayout)),
		"ALTER TABLE " + quotedChild + " ENABLE ROW LEVEL SECURITY",
		"ALTER TABLE " + quotedChild + " FORCE ROW LEVEL SECURITY",
	}
	for _, p := range policies {
		statements = append(statements, buildCreatePolicy(p, parent, name, quotedChild))
	}
	for _, g := range grants {
		statements = append(statements, "GRANT "+strings.Join(g.privileges, ", ")+" ON "+quotedChild+" TO "+g.grantee)
	}
	return statements, nil
}

func listPolicies(ctx context.Context, tx pgx.Tx, quotedParent string) ([]policy, error) {
	rows, err := tx.Query(ctx, `
		SELECT p.polname::text,
		       p.polcmd::text,
		       p.polpermissive,
		       ARRAY(SELECT CASE WHEN r = 0 THEN 'PUBLIC' ELSE r::regrole::text END FROM unnest(p.polroles) r),
		       pg_get_expr(p.polqual, p.polrelid),
		       pg_get_expr(p.polwithcheck, p.polrelid)
		FROM pg_policy p
		WHERE p.polrelid = $1::regclass
		ORDER BY p.polname`, quotedParent)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (policy, error) {
		var p policy
		err := row.Scan(&p.name, &p.command, &p.permissive, &p.roles, &p.using, &p.withCheck)
		return p, err
	})
}

func listGrants(ctx context.Context, tx pgx.Tx, quotedParent string) ([]grant, error) {
	rows, err := tx.Query(ctx, `
		SELECT CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE a.grantee::regrole::text END,
		       array_agg(a.privilege_type ORDER BY a.privilege_type)
		FROM pg_class c, aclexplode(c.relacl) a
		WHERE c.oid = $1::regclass AND a.grantee <> c.relowner
		GROUP BY 1
		ORDER BY 1`, quotedParent)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (grant, error) {
		var g grant
		err := row.Scan(&g.grantee, &g.privileges)
		return g, err
	})
}

func buildCreatePolicy(p policy, parent, child, quotedChild string) string {
	name := child + "_" + p.name
	if suffix, ok := strings.CutPrefix(p.name, parent); ok {
		name = child + suffix
	}
	kind := "PERMISSIVE"
	if !p.permissive {
		kind = "RESTRICTIVE"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE POLICY %s ON %s AS %s FOR %s TO %s",
		pgx.Identifier{name}.Sanitize(), quotedChild, kind, describePolicyCommand(p.command), strings.Join(p.roles, ", "))
	if p.using != nil {
		b.WriteString(" USING (" + *p.using + ")")
	}
	if p.withCheck != nil {
		b.WriteString(" WITH CHECK (" + *p.withCheck + ")")
	}
	return b.String()
}

func describePolicyCommand(command string) string {
	switch command {
	case "r":
		return "SELECT"
	case "a":
		return "INSERT"
	case "w":
		return "UPDATE"
	case "d":
		return "DELETE"
	default:
		return "ALL"
	}
}
