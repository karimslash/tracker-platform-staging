package store

import "testing"

// The migration set is the shape of the database. These tests are about the ledger itself:
// numbering, order and uniqueness, which are the three ways a migration set goes wrong quietly.
func TestMigrationsAreNumberedAndOrdered(t *testing.T) {
	all, err := migrations()
	if err != nil {
		t.Fatalf("migrations: %v", err)
	}
	if len(all) == 0 {
		t.Fatal("no migrations are embedded")
	}
	for i, m := range all {
		if m.version == "" || m.sql == "" {
			t.Fatalf("migration %d is empty: %+v", i, m)
		}
		if i > 0 && !lessVersion(all[i-1].version, m.version) {
			t.Fatalf("%s does not come after %s", m.version, all[i-1].version)
		}
	}
}

func TestMigrationVersionsAreNumericAndUnique(t *testing.T) {
	all, err := migrations()
	if err != nil {
		t.Fatalf("migrations: %v", err)
	}
	seen := map[string]bool{}
	for _, m := range all {
		for _, r := range m.version {
			if r < '0' || r > '9' {
				t.Fatalf("%s has a non-numeric version %q", m.name, m.version)
			}
		}
		if seen[m.version] {
			t.Fatalf("version %s is used twice", m.version)
		}
		seen[m.version] = true
	}
}

// Sorting by the number, not the filename: with ten migrations a string sort puts 10 before 9
// and the schema is built out of order.
func TestVersionOrderIsNumeric(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1", "2", true},
		{"9", "10", true},
		{"10", "9", false},
		{"009", "10", true},
		{"2", "2", false},
	}
	for _, c := range cases {
		if got := lessVersion(c.a, c.b); got != c.want {
			t.Errorf("lessVersion(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
