package db

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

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

