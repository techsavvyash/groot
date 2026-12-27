package migration

import "testing"

func TestReviewSeedsOnlyForFreshTablesInThisMigration(t *testing.T) {
	const create = "CREATE TABLE plans (payments integer PRIMARY KEY CHECK (payments BETWEEN 1 AND 120));\n"
	const insert = "INSERT INTO plans (payments) VALUES (1), (3);"
	for _, sql := range []string{
		create + insert,
		"-- initial plans\n" + create + "/* standalone */ INSERT INTO PLANS VALUES (1), (3)",
		"create table catalog (id bigint, label text, fee numeric, enabled boolean);\n" +
			"insert into catalog (id,label,fee,enabled) values (1,'a; b''s first',1.5,true), (2,NULL,-1.2,FALSE);",
	} {
		if review, err := classifySQL(sql); err != nil || review {
			t.Errorf("fresh-table seed: review=%v error=%v", review, err)
		}
	}
	for _, sql := range []string{
		insert, insert + create,
		"CREATE TABLE IF NOT EXISTS plans (payments integer);" + insert,
		"CREATE TABLE other.plans (payments integer);" + insert,
		"CREATE TABLE other (payments integer);" + insert,
		create + "INSERT INTO other.plans VALUES (1);",
		create + "INSERT INTO plans SELECT 2;",
		create + "INSERT INTO plans VALUES (now());",
		create + "INSERT INTO plans VALUES ((SELECT payment FROM other));",
		create + "INSERT INTO plans VALUES (1) ON CONFLICT (payments) DO UPDATE SET payments=2;",
		create + "INSERT INTO plans VALUES (1) RETURNING side_effect();",
		create + "INSERT INTO plans VALUES (1::integer);",
		create + "INSERT INTO plans VALUES (1 + 1);",
		create + "INSERT INTO plans VALUES (1), (other());",
		create + "INSERT INTO plans VALUES (1); DROP TABLE plans;",
		create + "INSERT INTO plans VALUES ('1' || '2');",
		create + insert + " DELETE FROM other;",
	} {
		if review, err := classifySQL(sql); err == nil && !review {
			t.Errorf("migration should require review: %s", sql)
		}
	}
}
