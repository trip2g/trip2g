package tgtd

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/stretchr/testify/require"

	"trip2g/internal/db"
	"trip2g/internal/logger"
	"trip2g/internal/model"
)

type storedAssets struct {
	files  map[string]string
	closed []string
}

func (s *storedAssets) NoteAssetsBySha256Hash(_ context.Context, sha256Hash string) ([]db.NoteAsset, error) {
	var rows []db.NoteAsset
	for name, data := range s.files {
		rows = append(rows, db.NoteAsset{Sha256Hash: sha256Hash, FileName: name, Size: int64(len(data))})
	}
	return rows, nil
}

func (s *storedAssets) GetAssetObject(_ context.Context, asset db.NoteAsset) (io.ReadCloser, error) {
	return &trackedReader{Reader: strings.NewReader(s.files[asset.FileName]), name: asset.FileName, assets: s}, nil
}

type trackedReader struct {
	io.Reader
	name   string
	assets *storedAssets
}

func (r *trackedReader) Close() error {
	r.assets.closed = append(r.assets.closed, r.name)
	return nil
}

type recordingUploadRPC struct {
	parts bytes.Buffer
}

func (r *recordingUploadRPC) UploadSaveFilePart(_ context.Context, request *tg.UploadSaveFilePartRequest) (bool, error) {
	r.parts.Write(request.Bytes)
	return true, nil
}

func (r *recordingUploadRPC) UploadSaveBigFilePart(_ context.Context, request *tg.UploadSaveBigFilePartRequest) (bool, error) {
	r.parts.Write(request.Bytes)
	return true, nil
}

func TestUploadAsset_PrivateAssetUploadsStoredBytes(t *testing.T) {
	assets := &storedAssets{files: map[string]string{"x.png": "stored-png-bytes"}}
	rpc := &recordingUploadRPC{}
	mediaURL := "https://example.com" + model.NoteAssetURLPath("abc123", "x.png")

	m := mediaUploader{up: uploader.NewUploader(rpc), assets: assets, log: &logger.TestLogger{}}

	uploaded, err := m.upload(context.Background(), mediaURL)
	require.NoError(t, err)

	file, ok := uploaded.(*tg.InputFile)
	require.True(t, ok, "expected *tg.InputFile, got %T", uploaded)
	require.Equal(t, "x.png", file.Name)
	require.Equal(t, "stored-png-bytes", rpc.parts.String())
	require.Equal(t, []string{"x.png"}, assets.closed)
}

func TestUploadAsset_MissingAsset(t *testing.T) {
	assets := &storedAssets{files: map[string]string{"other.png": "x"}}
	rpc := &recordingUploadRPC{}
	mediaURL := "https://example.com" + model.NoteAssetURLPath("abc123", "x.png")

	m := mediaUploader{up: uploader.NewUploader(rpc), assets: assets, log: &logger.TestLogger{}}

	_, err := m.upload(context.Background(), mediaURL)
	require.ErrorContains(t, err, "asset not found")
	require.Zero(t, rpc.parts.Len())
}

func TestMediaUploaderAlbum_UploadsEveryStoredFile(t *testing.T) {
	assets := &storedAssets{files: map[string]string{"a.png": "aaa", "b.png": "bbb"}}
	rpc := &recordingUploadRPC{}
	m := mediaUploader{up: uploader.NewUploader(rpc), assets: assets, log: &logger.TestLogger{}}
	mediaURLs := []string{
		"https://example.com" + model.NoteAssetURLPath("h1", "a.png"),
		"https://example.com" + model.NoteAssetURLPath("h2", "b.png"),
	}

	options, err := m.album(context.Background(), mediaURLs, "caption")
	require.NoError(t, err)
	require.Len(t, options, 2)
	require.Equal(t, "aaabbb", rpc.parts.String())
	require.Equal(t, []string{"a.png", "b.png"}, assets.closed)
}
