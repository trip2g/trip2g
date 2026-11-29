package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"trip2g/internal/db"

	"github.com/stretchr/testify/require"
)

func TestAStoredAPIKeyHashIsNotAKey(t *testing.T) {
	s := newStore(t, "https://consumer.test")
	s.load(t)
	ctx := context.Background()

	const key = "real-instance-key"
	hash := sha256.Sum256([]byte(key))
	stored := hex.EncodeToString(hash[:])

	params := db.InsertAPIKeyParams{Value: stored, CreatedBy: s.adminID, Description: "test"}
	_, err := s.app.WriteQueries.InsertAPIKey(ctx, params)
	require.NoError(t, err)

	valid, err := s.app.ValidAPIKey(ctx, key)
	require.NoError(t, err)
	require.True(t, valid, "the key itself works")

	valid, err = s.app.ValidAPIKey(ctx, stored)
	require.NoError(t, err)
	require.False(t, valid, "the stored hash must not work as a key")
}
