package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"trip2g/internal/logger"
)

func sha256Hex(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func TestSetupHashesAPIKeysStoredInPlaintext(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "test.db")
	config := SetupConfig{SkipDump: true, DatabaseFile: dbFile, Logger: &logger.TestLogger{Prefix: "[test]"}}

	conn, err := Setup(config)
	require.NoError(t, err)

	const legacy = "LegacyPlainKey0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN"
	hashed := sha256Hex("new-key")

	_, err = conn.Exec(`insert into users (id, email) values (1, 'a@example.com')`)
	require.NoError(t, err)
	_, err = conn.Exec(`insert into admins (user_id) values (1)`)
	require.NoError(t, err)
	_, err = conn.Exec(`insert into api_keys (id, value, created_by) values (1, ?, 1), (2, ?, 1)`, legacy, hashed)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	conn, err = Setup(config)
	require.NoError(t, err)
	defer conn.Close()

	values := map[int64]string{}
	rows, err := conn.Query(`select id, value from api_keys`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id int64
		var value string
		require.NoError(t, rows.Scan(&id, &value))
		values[id] = value
	}
	require.NoError(t, rows.Err())

	require.Equal(t, map[int64]string{1: sha256Hex(legacy), 2: hashed}, values)
}

func TestSetupHashesPlaintextAPIKeysWhileAnotherWriterHoldsTheLock(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "test.db")
	config := SetupConfig{SkipDump: true, DatabaseFile: dbFile, Logger: &logger.TestLogger{Prefix: "[test]"}}

	conn, err := Setup(config)
	require.NoError(t, err)

	const legacy = "LegacyPlainKey0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN"

	_, err = conn.Exec(`insert into users (id, email) values (1, 'a@example.com')`)
	require.NoError(t, err)
	_, err = conn.Exec(`insert into admins (user_id) values (1)`)
	require.NoError(t, err)
	_, err = conn.Exec(`insert into api_keys (id, value, created_by) values (1, ?, 1)`, legacy)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	other, err := sql.Open("sqlite", "file:"+dbFile+"?_txlock=immediate")
	require.NoError(t, err)
	defer other.Close()

	held, err := other.Begin()
	require.NoError(t, err)
	_, err = held.Exec(`insert into api_keys (id, value, created_by) values (2, ?, 1)`, sha256Hex("other"))
	require.NoError(t, err)

	released := make(chan error, 1)
	go func() {
		time.Sleep(500 * time.Millisecond)
		released <- held.Commit()
	}()

	conn, err = Setup(config)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, <-released)

	var value string
	require.NoError(t, conn.QueryRow(`select value from api_keys where id = 1`).Scan(&value))
	require.Equal(t, sha256Hex(legacy), value)
}
