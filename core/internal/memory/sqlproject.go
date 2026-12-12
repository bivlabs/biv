package memory

import (
	"context"
	"database/sql"
)

type projection struct {
	tx     *sql.Tx
	schema string
}

func (p projection) apply(ctx context.Context, r Record) error {
	put := func(table string, values string, conflict string, args ...any) error {
		_, err := p.tx.ExecContext(ctx, "INSERT INTO "+p.schema+table+" VALUES ("+values+") "+conflict, args...)
		return err
	}
	if a := r.Applicability; a != nil {
		return put("memory_applicability_receipt", "?,?", "", a.RequestID, r.Revision)
	}
	if c := r.Control; c != nil {
		return put("memory_control_receipt", "?,?,?,?", "", c.Change.Workspace, c.Change.SessionID, c.Change.RequestID, r.Revision)
	}
	c := r.Change
	if err := put("memory_current", "?,?,?,?,?,?", "ON CONFLICT(scope,workspace,id) DO UPDATE SET rev=excluded.rev,retracted=excluded.retracted,erased=excluded.erased", c.Scope, c.Workspace, c.ID, r.Revision, c.Retract, c.Erase); err != nil {
		return err
	}
	k := receipt(c, r.Origin)
	if err := put("memory_receipt", "?,?,?,?", "", k.kind, k.run, k.request, r.Revision); err != nil {
		return err
	}
	if f, ok := factFor(r); ok {
		if c.Scope == "workspace" {
			if err := put("workspace_project", "?,?", "ON CONFLICT(workspace) DO NOTHING", c.Workspace, c.Metadata.Project); err != nil {
				return err
			}
		}
		return put("user_model_fact", "?,?,?,?,?,?,?,?,?", `ON CONFLICT(scope,workspace,uid) DO UPDATE SET source_rev=excluded.source_rev,type=excluded.type,state=excluded.state,confidence_kind=excluded.confidence_kind,review_due=excluded.review_due,expires=excluded.expires`, f.Scope, f.Workspace, f.UID, f.SourceRevision, f.Type, f.State, f.ConfidenceKind, f.ReviewDue, f.Expires)
	}
	return nil
}

var summaryTables = [...]struct{ name, keys string }{
	{"memory_current", "scope,workspace,id"}, {"memory_receipt", "origin_kind,origin_run,request_id"},
	{"memory_control_receipt", "workspace,session_id,request_id"}, {"memory_applicability_receipt", "request_id"},
	{"workspace_project", "workspace"}, {"user_model_fact", "scope,workspace,uid"},
}

func verifyProjections(ctx context.Context, tx *sql.Tx, records []Record) error {
	for _, t := range summaryTables {
		ddl := "CREATE TEMP TABLE " + t.name + " AS SELECT * FROM main." + t.name + " LIMIT 0; CREATE UNIQUE INDEX temp.fold_" + t.name + " ON " + t.name + "(" + t.keys + ")"
		if _, err := tx.ExecContext(ctx, ddl); err != nil {
			return err
		}
	}
	p := projection{tx, "temp."}
	for _, r := range records {
		if err := p.apply(ctx, r); err != nil {
			return err
		}
	}
	for _, t := range summaryTables {
		actual, expected := "main."+t.name, "temp."+t.name
		diff := func(a, b string) string { return "EXISTS(SELECT * FROM " + a + " EXCEPT SELECT * FROM " + b + ")" }
		var mismatch bool
		if err := tx.QueryRowContext(ctx, "SELECT "+diff(actual, expected)+" OR "+diff(expected, actual)).Scan(&mismatch); err != nil {
			return err
		}
		if mismatch {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+actual+"; INSERT INTO "+actual+" SELECT * FROM "+expected); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE "+expected); err != nil {
			return err
		}
	}
	return nil
}
