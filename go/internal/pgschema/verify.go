// Package pgschema checks the PostgreSQL catalog against GAR's GORM models.
// The caller owns the transaction. No probe migrates tables or reads stored rows.
package pgschema

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// Present detects any object with an owned table name. An incomplete
// profile is an existing profile and must never trigger table creation.
func Present(db *gorm.DB, models []any) (bool, error) {
	var names []string
	for _, model := range models {
		st := &gorm.Statement{DB: db}
		if err := st.Parse(model); err != nil {
			return false, err
		}
		names = append(names, st.Schema.Table)
	}
	return AnyNamed(db, names)
}

// AnyNamed looks only in the caller's selected schema.
func AnyNamed(db *gorm.DB, names []string) (bool, error) {
	var found bool
	err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_class r
        JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace
        WHERE n.nspname=pg_catalog.current_schema() AND r.relname IN ?)`, names).Row().Scan(&found)
	return found, err
}

// Verify checks all required tables, columns, keys and model-defined checks.
// Objects belonging to other components may coexist in the same schema.
func Verify(db *gorm.DB, models []any) error {
	if db.Name() != "postgres" {
		return fmt.Errorf("PostgreSQL required")
	}
	var ns string
	if err := db.Raw("SELECT COALESCE(pg_catalog.current_schema(), '')").Row().Scan(&ns); err != nil {
		return err
	}
	if ns == "" {
		return fmt.Errorf("no selected schema")
	}
	var tables []string
	if err := db.Raw("SELECT r.relname FROM pg_catalog.pg_class r JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace WHERE n.nspname=? AND r.relkind IN ('r','p')", ns).Scan(&tables).Error; err != nil {
		return err
	}
	present := map[string]bool{}
	for _, name := range tables {
		present[name] = true
	}
	for _, model := range models {
		st := &gorm.Statement{DB: db}
		if err := st.Parse(model); err != nil {
			return err
		}
		s := st.Schema
		if !present[s.Table] {
			return fmt.Errorf("missing table %s", s.Table)
		}
		if err := verifyNativeColumns(db, ns, s, s.DBNames); err != nil {
			return err
		}
		if err := verifyKeys(db, ns, s); err != nil {
			return err
		}
		if err := verifyModelChecks(db, ns, s); err != nil {
			return err
		}
	}
	return nil
}

func verifyNativeColumns(db *gorm.DB, ns string, s *schema.Schema, names []string) error {
	type column struct {
		Name, Type, DefaultExpr string
		NotNull                 bool
	}
	var cols []column
	err := db.Raw(`SELECT a.attname AS name,pg_catalog.format_type(a.atttypid,a.atttypmod) AS type,
 a.attnotnull AS not_null,COALESCE(pg_catalog.pg_get_expr(d.adbin,d.adrelid),'') AS default_expr
 FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class r ON r.oid=a.attrelid
 JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace
 LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid=r.oid AND d.adnum=a.attnum
 WHERE n.nspname=? AND r.relname=? AND a.attnum>0 AND NOT a.attisdropped AND a.attname IN ?`, ns, s.Table, names).Scan(&cols).Error
	if err != nil {
		return err
	}
	if len(cols) != len(names) {
		return fmt.Errorf("missing required columns on %s", s.Table)
	}
	for _, col := range cols {
		f := s.FieldsByDBName[col.Name]
		if f == nil {
			return fmt.Errorf("invalid required field %s.%s", s.Table, col.Name)
		}
		typ := strings.Replace(db.DataTypeOf(f), "varchar(", "character varying(", 1)
		if typ == "timestamptz" {
			typ = "timestamp with time zone"
		}
		def := ""
		if f.HasDefaultValue {
			switch v := f.DefaultValueInterface.(type) {
			case string:
				cast := strings.Split(typ, "(")[0]
				def = "'" + strings.ReplaceAll(v, "'", "''") + "'::" + cast
			case int64, uint64, bool:
				def = fmt.Sprint(v)
			default:
				return fmt.Errorf("unsupported model default %s.%s", s.Table, col.Name)
			}
		}
		if typ != col.Type || col.NotNull != (f.NotNull || f.PrimaryKey) || col.DefaultExpr != def {
			return fmt.Errorf("incompatible column %s.%s", s.Table, col.Name)
		}
	}
	return nil
}

func verifyKeys(db *gorm.DB, ns string, s *schema.Schema) error {
	// Stores use ON CONFLICT DO NOTHING without a target. Even
	// an initially immediate deferrable key can prevent that insert.
	var pk []string
	err := db.Raw(`SELECT a.attname FROM pg_catalog.pg_constraint c JOIN pg_catalog.pg_class r ON r.oid=c.conrelid
 JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace CROSS JOIN LATERAL unnest(c.conkey) WITH ORDINALITY k(num,ord)
 JOIN pg_catalog.pg_attribute a ON a.attrelid=r.oid AND a.attnum=k.num
 WHERE n.nspname=? AND r.relname=? AND c.contype='p' AND c.convalidated
 AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint d
   WHERE d.conrelid=c.conrelid AND d.contype IN ('p','u','x') AND d.condeferrable)
 ORDER BY k.ord`, ns, s.Table).Scan(&pk).Error
	if err != nil {
		return err
	}
	if strings.Join(pk, ",") != strings.Join(s.PrimaryFieldDBNames, ",") {
		return fmt.Errorf("invalid primary key or deferrable conflict constraint on %s", s.Table)
	}
	for _, idx := range s.ParseIndexes() {
		var rows []nativeKey
		err = db.Raw(`SELECT pg_catalog.pg_get_indexdef(i.indexrelid,k.pos,false) AS name, i.indisvalid AS valid, i.indisready AS ready, i.indislive AS live, i.indoption[k.pos-1] AS options,
   COALESCE(pg_catalog.pg_get_expr(i.indpred,i.indrelid,false),'') AS predicate
   FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class r ON r.oid=i.indrelid
   JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace JOIN pg_catalog.pg_class ix ON ix.oid=i.indexrelid
   JOIN pg_catalog.pg_am am ON am.oid=ix.relam CROSS JOIN LATERAL generate_series(1,i.indnkeyatts) k(pos)
   WHERE n.nspname=? AND r.relname=? AND ix.relname=? AND am.amname='btree'
   AND i.indisunique=? AND i.indimmediate
   AND i.indexprs IS NULL AND i.indnkeyatts=i.indnatts ORDER BY k.pos`, ns, s.Table, idx.Name, idx.Class == "UNIQUE").Scan(&rows).Error
		if err != nil {
			return err
		}
		predicate, err := modelExpression(db, ns, s.Table, idx.Where)
		if err != nil {
			return err
		}
		var keys, want []string
		for _, row := range rows {
			if !row.usable() || row.Predicate != predicate {
				return fmt.Errorf("unusable index %s on %s", idx.Name, s.Table)
			}
			keys = append(keys, row.Name)
		}
		for _, f := range idx.Fields {
			want = append(want, f.DBName)
		}
		if len(keys) == 0 || strings.Join(keys, ",") != strings.Join(want, ",") {
			return fmt.Errorf("invalid index %s on %s", idx.Name, s.Table)
		}
	}
	return nil
}

type nativeKey struct {
	Name, Predicate    string
	Valid, Ready, Live bool
	Options            int
}

func (k nativeKey) usable() bool { return k.Valid && k.Ready && k.Live && k.Options == 0 }

func quoteNativeIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Both sides are deparsed by the same PostgreSQL server. EXPLAIN without
// ANALYZE plans the trusted, model-defined expression; it never runs it or
// injects a database-supplied expression into SQL. Parentheses, casts,
// operators and literals remain significant.
func verifyModelChecks(db *gorm.DB, ns string, s *schema.Schema) error {
	for _, check := range s.ParseCheckConstraints() {
		var got []string
		if err := db.Raw(`SELECT pg_catalog.pg_get_expr(c.conbin,c.conrelid,false)
   FROM pg_catalog.pg_constraint c JOIN pg_catalog.pg_class r ON r.oid=c.conrelid
   JOIN pg_catalog.pg_namespace n ON n.oid=r.relnamespace
   WHERE n.nspname=? AND r.relname=? AND c.conname=? AND c.contype='c' AND c.convalidated`, ns, s.Table, check.Name).Scan(&got).Error; err != nil {
			return err
		}
		if len(got) != 1 {
			return fmt.Errorf("missing or unvalidated check %s on %s", check.Name, s.Table)
		}
		expression, err := modelExpression(db, ns, s.Table, check.Constraint)
		if err != nil {
			return err
		}
		if expression != canonicalCatalogCheck(got[0]) {
			return fmt.Errorf("incompatible check %s on %s", check.Name, s.Table)
		}
	}
	return nil
}

func modelExpression(db *gorm.DB, ns, table, expr string) (string, error) {
	if expr == "" {
		return "", nil
	}
	var raw []byte
	if err := db.Raw("EXPLAIN (VERBOSE, COSTS OFF, FORMAT JSON) SELECT " + expr + " FROM ONLY " + quoteNativeIdent(ns) + "." + quoteNativeIdent(table)).Row().Scan(&raw); err != nil {
		return "", err
	}
	var plans []struct{ Plan struct{ Output []string } }
	if err := json.Unmarshal(raw, &plans); err != nil {
		return "", err
	}
	if len(plans) != 1 || len(plans[0].Plan.Output) != 1 {
		return "", fmt.Errorf("unexpected expression plan on %s", table)
	}
	return plans[0].Plan.Output[0], nil
}

// Plans may fold PostgreSQL's constant ARRAY used for a text-valued IN check.
// Normalize only that exact literal-only catalog form, never arbitrary SQL.
var catalogTextArray = regexp.MustCompile(`\(ARRAY\[('[a-z_]+'::character varying(?:, '[a-z_]+'::character varying)*)\]\)::text\[\]`)
var catalogTextElement = regexp.MustCompile(`'([a-z_]+)'::character varying`)

func canonicalCatalogCheck(expr string) string {
	return catalogTextArray.ReplaceAllStringFunc(expr, func(a string) string {
		elements := catalogTextElement.FindAllStringSubmatch(a, -1)
		values := make([]string, len(elements))
		for i, e := range elements {
			values[i] = e[1]
		}
		return "'{" + strings.Join(values, ",") + "}'::text[]"
	})
}
