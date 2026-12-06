package sendtelegrammessage_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"trip2g/internal/case/backjob/sendtelegrammessage"
	"trip2g/internal/db"
	"trip2g/internal/logger"
	"trip2g/internal/model"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/stretchr/testify/require"
)

//go:generate go tool github.com/matryer/moq -out mocks_test.go -pkg sendtelegrammessage_test . Env

type Env interface {
	SendTelegramMessage(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error)
	InsertTelegramPublishSentMessage(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error
	CheckTelegramPublishSentMessageExists(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error)
	LatestNoteViews() *model.NoteViews
	UpdateTelegramPublishPost(ctx context.Context, notePathID int64) error
	Logger() logger.Logger
}

func TestResolve_Success_TextOnly(t *testing.T) {
	ctx := context.Background()

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Test message",
			Media:   []string{},
		},
		Instant: false,
	}

	env := &EnvMock{
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil // Message doesn't exist yet
		},
		SendTelegramMessageFunc: func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
			if chatID != 456 {
				t.Errorf("expected chatID 456, got %d", chatID)
			}
			return 111, nil
		},
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			if arg.NotePathID != 123 {
				t.Errorf("expected NotePathID 123, got %d", arg.NotePathID)
			}
			if arg.ChatID != 456 {
				t.Errorf("expected ChatID 456, got %d", arg.ChatID)
			}
			if arg.MessageID != 111 {
				t.Errorf("expected MessageID 111, got %d", arg.MessageID)
			}
			if arg.Instant {
				t.Error("expected Instant false, got true")
			}
			if arg.Content != "Test message" {
				t.Errorf("expected Content 'Test message', got %s", arg.Content)
			}
			if arg.ContentHash == "" {
				t.Error("expected ContentHash not empty")
			}
			return nil
		},
		ClearTelegramPublishNoteLastErrorFunc: func(ctx context.Context, notePathID int64) error {
			return nil
		},
		SetTelegramPublishNoteLastErrorFunc: func(ctx context.Context, arg db.SetTelegramPublishNoteLastErrorParams) error {
			return nil
		},
	}

	err := sendtelegrammessage.Resolve(ctx, env, params)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(env.SendTelegramMessageCalls()) != 1 {
		t.Errorf("expected SendTelegramMessage to be called once, got %d", len(env.SendTelegramMessageCalls()))
	}

	if len(env.InsertTelegramPublishSentMessageCalls()) != 1 {
		t.Errorf("expected InsertTelegramPublishSentMessage to be called once, got %d", len(env.InsertTelegramPublishSentMessageCalls()))
	}
}

func TestResolve_Success_Instant(t *testing.T) {
	ctx := context.Background()

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Instant message",
			Media:   []string{},
		},
		Instant: true,
	}

	env := &EnvMock{
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil
		},
		SendTelegramMessageFunc: func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
			return 222, nil
		},
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			if !arg.Instant {
				t.Error("expected Instant true, got false")
			}
			return nil
		},
		ClearTelegramPublishNoteLastErrorFunc: func(ctx context.Context, notePathID int64) error {
			return nil
		},
		SetTelegramPublishNoteLastErrorFunc: func(ctx context.Context, arg db.SetTelegramPublishNoteLastErrorParams) error {
			return nil
		},
	}

	err := sendtelegrammessage.Resolve(ctx, env, params)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

type closeTracker struct {
	io.Reader
	closed bool
}

func (c *closeTracker) Close() error {
	c.closed = true
	return nil
}

func assetStorageEnv(t *testing.T, files map[string]string) (*EnvMock, map[string]*closeTracker) {
	t.Helper()

	opened := map[string]*closeTracker{}

	env := &EnvMock{
		LoggerFunc: func() logger.Logger {
			return &logger.TestLogger{}
		},
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil
		},
		TelegramCaptionLengthLimitFunc: func(ctx context.Context, accountID *int64) int {
			return 1024
		},
		NoteAssetsBySha256HashFunc: func(ctx context.Context, sha256Hash string) ([]db.NoteAsset, error) {
			var assets []db.NoteAsset
			for name := range files {
				assets = append(assets, db.NoteAsset{Sha256Hash: sha256Hash, FileName: name})
			}
			return assets, nil
		},
		GetAssetObjectFunc: func(ctx context.Context, asset db.NoteAsset) (io.ReadCloser, error) {
			reader := &closeTracker{Reader: strings.NewReader(files[asset.FileName])}
			opened[asset.FileName] = reader
			return reader, nil
		},
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			return nil
		},
		ClearTelegramPublishNoteLastErrorFunc: func(ctx context.Context, notePathID int64) error {
			return nil
		},
		SetTelegramPublishNoteLastErrorFunc: func(ctx context.Context, arg db.SetTelegramPublishNoteLastErrorParams) error {
			return nil
		},
	}

	return env, opened
}

func uploadedBytes(t *testing.T, file tgbotapi.RequestFileData) (string, string) {
	t.Helper()

	reader, ok := file.(tgbotapi.FileReader)
	require.True(t, ok, "media must be uploaded as a file, got %T", file)

	data, err := io.ReadAll(reader.Reader)
	require.NoError(t, err)

	return reader.Name, string(data)
}

func TestResolve_PrivateAssetPhotoUploadedAsFile(t *testing.T) {
	env, opened := assetStorageEnv(t, map[string]string{"x.png": "png-bytes"})

	var sent tgbotapi.Chattable
	env.SendTelegramMessageFunc = func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
		photo, ok := msg.(tgbotapi.PhotoConfig)
		require.True(t, ok, "expected PhotoConfig, got %T", msg)
		name, data := uploadedBytes(t, photo.File)
		require.Equal(t, "x.png", name)
		require.Equal(t, "png-bytes", data)
		sent = msg
		return 333, nil
	}

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Message with image",
			Media:   []string{"https://example.com" + model.NoteAssetURLPath("abc123", "x.png")},
		},
	}

	err := sendtelegrammessage.Resolve(context.Background(), env, params)
	require.NoError(t, err)
	require.NotNil(t, sent)
	require.Equal(t, "abc123", env.NoteAssetsBySha256HashCalls()[0].Sha256Hash)
	require.True(t, opened["x.png"].closed)
	require.Equal(t, int64(333), env.InsertTelegramPublishSentMessageCalls()[0].Arg.MessageID)
}

func TestResolve_MediaGroupUploadedAsFiles(t *testing.T) {
	env, opened := assetStorageEnv(t, map[string]string{
		"a.png": "a-bytes",
		"b.mp4": "b-bytes",
	})

	env.SendTelegramMessageFunc = func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
		group, ok := msg.(tgbotapi.MediaGroupConfig)
		require.True(t, ok, "expected MediaGroupConfig, got %T", msg)
		require.Len(t, group.Media, 2)

		photo, ok := group.Media[0].(tgbotapi.InputMediaPhoto)
		require.True(t, ok, "expected InputMediaPhoto, got %T", group.Media[0])
		name, data := uploadedBytes(t, photo.Media)
		require.Equal(t, "a.png", name)
		require.Equal(t, "a-bytes", data)
		require.Equal(t, "Group caption", photo.Caption)

		video, ok := group.Media[1].(tgbotapi.InputMediaVideo)
		require.True(t, ok, "expected InputMediaVideo, got %T", group.Media[1])
		name, data = uploadedBytes(t, video.Media)
		require.Equal(t, "b.mp4", name)
		require.Equal(t, "b-bytes", data)

		return 444, nil
	}

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Group caption",
			Media: []string{
				"https://example.com" + model.NoteAssetURLPath("h1", "a.png"),
				"https://example.com" + model.NoteAssetURLPath("h2", "b.mp4"),
			},
		},
	}

	err := sendtelegrammessage.Resolve(context.Background(), env, params)
	require.NoError(t, err)
	require.True(t, opened["a.png"].closed)
	require.True(t, opened["b.mp4"].closed)
	require.Equal(t, int64(444), env.InsertTelegramPublishSentMessageCalls()[0].Arg.MessageID)
}

func TestResolve_MissingAssetStoresError(t *testing.T) {
	env, _ := assetStorageEnv(t, map[string]string{"other.png": "x"})

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Message with image",
			Media:   []string{"https://example.com" + model.NoteAssetURLPath("abc", "x.png")},
		},
	}

	err := sendtelegrammessage.Resolve(context.Background(), env, params)
	require.ErrorContains(t, err, "asset not found")
	require.Empty(t, env.SendTelegramMessageCalls())
	require.Len(t, env.SetTelegramPublishNoteLastErrorCalls(), 1)
}

func TestResolve_Error_SendMessage(t *testing.T) {
	ctx := context.Background()

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Test message",
			Media:   []string{},
		},
		Instant: false,
	}

	expectedErr := errors.New("telegram API error")

	env := &EnvMock{
		LoggerFunc: func() logger.Logger {
			return &logger.TestLogger{}
		},
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil
		},
		SendTelegramMessageFunc: func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
			return 0, expectedErr
		},
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			t.Error("should not insert sent message when send fails")
			return nil
		},
		ClearTelegramPublishNoteLastErrorFunc: func(ctx context.Context, notePathID int64) error {
			return nil
		},
		SetTelegramPublishNoteLastErrorFunc: func(ctx context.Context, arg db.SetTelegramPublishNoteLastErrorParams) error {
			return nil
		},
	}

	err := sendtelegrammessage.Resolve(ctx, env, params)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error to wrap %v, got %v", expectedErr, err)
	}

	if len(env.InsertTelegramPublishSentMessageCalls()) != 0 {
		t.Errorf("expected InsertTelegramPublishSentMessage not to be called, got %d calls", len(env.InsertTelegramPublishSentMessageCalls()))
	}
}

func TestResolve_Error_InsertSentMessage(t *testing.T) {
	ctx := context.Background()

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Test message",
			Media:   []string{},
		},
		Instant: false,
	}

	expectedErr := errors.New("database error")

	env := &EnvMock{
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil
		},
		SendTelegramMessageFunc: func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
			return 444, nil
		},
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			return expectedErr
		},
	}

	err := sendtelegrammessage.Resolve(ctx, env, params)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	if !errors.Is(err, expectedErr) {
		t.Errorf("expected error to wrap %v, got %v", expectedErr, err)
	}
}

func TestResolve_ContentHash_Consistency(t *testing.T) {
	ctx := context.Background()

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Consistent content",
			Media:   []string{},
		},
		Instant: false,
	}

	var firstHash string

	env := &EnvMock{
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil
		},
		SendTelegramMessageFunc: func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
			return 555, nil
		},
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			if firstHash == "" {
				firstHash = arg.ContentHash
			}
			return nil
		},
		ClearTelegramPublishNoteLastErrorFunc: func(ctx context.Context, notePathID int64) error {
			return nil
		},
		SetTelegramPublishNoteLastErrorFunc: func(ctx context.Context, arg db.SetTelegramPublishNoteLastErrorParams) error {
			return nil
		},
	}

	// Run twice with same content
	err := sendtelegrammessage.Resolve(ctx, env, params)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	secondHash := ""
	env.CheckTelegramPublishSentMessageExistsFunc = func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
		return 0, nil
	}
	env.InsertTelegramPublishSentMessageFunc = func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
		secondHash = arg.ContentHash
		return nil
	}

	err = sendtelegrammessage.Resolve(ctx, env, params)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if firstHash != secondHash {
		t.Errorf("expected consistent hash, got %s and %s", firstHash, secondHash)
	}
}

// errRateLimit carries the "Too Many Requests" marker telegram.HandleRateLimit
// looks for; "retry after 0" keeps the retry delay at the 1s floor for tests.
var errRateLimit = errors.New("Too Many Requests: retry after 0") //nolint:staticcheck // mirrors literal Telegram API error text

func sendRetryParams() model.TelegramSendPostParams {
	return model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "Test message",
			Media:   []string{},
		},
	}
}

func sendRetryEnv(sendFn func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error)) *EnvMock {
	return &EnvMock{
		LoggerFunc: func() logger.Logger { return &logger.DummyLogger{} },
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil
		},
		SendTelegramMessageFunc: sendFn,
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			return nil
		},
		ClearTelegramPublishNoteLastErrorFunc: func(ctx context.Context, notePathID int64) error {
			return nil
		},
		SetTelegramPublishNoteLastErrorFunc: func(ctx context.Context, arg db.SetTelegramPublishNoteLastErrorParams) error {
			return nil
		},
	}
}

func TestResolve_RateLimit_RetriedThenSucceeds(t *testing.T) {
	calls := 0
	env := sendRetryEnv(func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
		calls++
		if calls == 1 {
			return 0, errRateLimit
		}
		return 111, nil
	})

	err := sendtelegrammessage.Resolve(context.Background(), env, sendRetryParams())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 send attempts (1 retry), got %d", calls)
	}
	if len(env.InsertTelegramPublishSentMessageCalls()) != 1 {
		t.Errorf("expected message inserted once after retry, got %d", len(env.InsertTelegramPublishSentMessageCalls()))
	}
}

func TestResolve_RateLimit_RetriesExhausted(t *testing.T) {
	env := sendRetryEnv(func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
		return 0, errRateLimit
	})

	err := sendtelegrammessage.Resolve(context.Background(), env, sendRetryParams())
	if err == nil {
		t.Fatal("expected error after retries exhausted, got nil")
	}
	if got := len(env.SendTelegramMessageCalls()); got != 3 {
		t.Errorf("expected 3 send attempts (max), got %d", got)
	}
}

func TestResolve_RateLimit_CtxCancelledDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	env := sendRetryEnv(func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
		cancel() // cancel before the retry wait
		return 0, errRateLimit
	})

	err := sendtelegrammessage.Resolve(ctx, env, sendRetryParams())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if got := len(env.SendTelegramMessageCalls()); got != 1 {
		t.Errorf("expected 1 send attempt before ctx cancel, got %d", got)
	}
}

func TestResolve_NonRateLimit_NoRetry(t *testing.T) {
	env := sendRetryEnv(func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
		return 0, errors.New("some other telegram error")
	})

	err := sendtelegrammessage.Resolve(context.Background(), env, sendRetryParams())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := len(env.SendTelegramMessageCalls()); got != 1 {
		t.Errorf("expected 1 send attempt (no retry), got %d", got)
	}
}

func TestResolve_EmptyContent(t *testing.T) {
	ctx := context.Background()

	params := model.TelegramSendPostParams{
		NotePathID:     123,
		DBChatID:       456,
		TelegramChatID: 789,
		Post: model.TelegramPost{
			Content: "",
			Media:   []string{},
		},
		Instant: false,
	}

	env := &EnvMock{
		CheckTelegramPublishSentMessageExistsFunc: func(ctx context.Context, arg db.CheckTelegramPublishSentMessageExistsParams) (int64, error) {
			return 0, nil
		},
		SendTelegramMessageFunc: func(ctx context.Context, chatID int64, msg tgbotapi.Chattable) (int64, error) {
			return 666, nil
		},
		InsertTelegramPublishSentMessageFunc: func(ctx context.Context, arg db.InsertTelegramPublishSentMessageParams) error {
			if arg.Content != "" {
				t.Errorf("expected empty content, got %s", arg.Content)
			}
			if arg.ContentHash == "" {
				t.Error("expected ContentHash not empty even for empty content")
			}
			return nil
		},
		ClearTelegramPublishNoteLastErrorFunc: func(ctx context.Context, notePathID int64) error {
			return nil
		},
		SetTelegramPublishNoteLastErrorFunc: func(ctx context.Context, arg db.SetTelegramPublishNoteLastErrorParams) error {
			return nil
		},
	}

	err := sendtelegrammessage.Resolve(ctx, env, params)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
