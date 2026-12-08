//go:build ignore

package fixtures

import (
	"database/sql"
	"fmt"
)

func lookup(db *sql.DB, name string) {
	// ruleid: go-sql-built-from-a-string
	db.Query(fmt.Sprintf("SELECT * FROM users WHERE name = '%s'", name))
	// ruleid: go-sql-built-from-a-string
	db.Exec("DELETE FROM users WHERE name = '" + name + "'")
	// ok: go-sql-built-from-a-string
	db.Query("SELECT * FROM users WHERE name = $1", name)
	// ok: go-sql-built-from-a-string
	db.QueryRow("SELECT count(*) FROM users")
}
