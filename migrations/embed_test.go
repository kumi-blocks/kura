package migrations

import (
	"io/fs"
	"testing"
)

func TestEveryGroupIsEmbedded(t *testing.T) {
	for _, group := range []string{"holders", "catalog", "ledger", "read"} {
		files, err := fs.Glob(FS, group+"/*.sql")
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Errorf("no migration embedded for %s", group)
		}
	}
}
