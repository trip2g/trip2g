package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
)

// hashPlaintextAPIKeys replaces every api_keys.value that is not a sha256 hex
// digest with the digest of itself. Keys created before keys were hashed were
// stored as they were issued; after this they keep working through the hashed
// lookup, which is the only one. SQLite has no sha256, so this runs in Go on
// the writer connection rather than as a migration. That connection begins
// immediate and waits out busy_timeout, so instances booting on one file
// queue for the write lock instead of failing.
//
// A row is told apart by its shape alone. A legacy key was 64 characters of
// [A-Za-z0-9]; one that is also 64 lowercase hex characters (odds about
// 10^-38) is taken for a digest and left alone, so that key stops working.
func hashPlaintextAPIKeys(conn *sql.DB) error {
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after commit

	plaintext, err := plaintextAPIKeys(tx)
	if err != nil {
		return err
	}

	for id, value := range plaintext {
		hash := sha256.Sum256([]byte(value))

		_, err = tx.Exec(`update api_keys set value = ? where id = ?`, hex.EncodeToString(hash[:]), id)
		if err != nil {
			return fmt.Errorf("api key %d: %w", id, err)
		}
	}

	return tx.Commit()
}

func plaintextAPIKeys(tx *sql.Tx) (map[int64]string, error) {
	rows, err := tx.Query(`select id, value from api_keys where length(value) != 64 or value glob '*[^0-9a-f]*'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	plaintext := map[int64]string{}
	for rows.Next() {
		var id int64
		var value string
		err = rows.Scan(&id, &value)
		if err != nil {
			return nil, err
		}
		plaintext[id] = value
	}

	return plaintext, rows.Err()
}
