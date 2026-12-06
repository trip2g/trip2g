package main

import (
	"bufio"
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

// Streamed bodies (assets) are compressed in a separate goroutine, so a
// panic there takes down the whole process.
func TestPublicServerCompressesStreamedBody(t *testing.T) {
	body := bytes.Repeat([]byte("body { color: red; }\n"), 4096)

	handler := func(ctx *fasthttp.RequestCtx) {
		ctx.SetContentType("text/css")
		ctx.SetBodyStream(bytes.NewReader(body), len(body))
	}

	for _, encoding := range []string{"zstd", "gzip", "deflate"} {
		t.Run(encoding, func(t *testing.T) {
			ln := serveInMemory(t, newHTTPServer(handler, time.Second, testBodyLimit))
			conn := dial(t, ln)

			send(conn, []byte("GET /app.css HTTP/1.1\r\nHost: trip2g.test\r\nAccept-Encoding: "+encoding+"\r\n\r\n"))

			resp := readResponse(t, bufio.NewReader(conn))
			require.Equal(t, fasthttp.StatusOK, resp.StatusCode())
			require.Equal(t, encoding, string(resp.Header.ContentEncoding()))

			decoded, err := decodeBody(resp, encoding)
			require.NoError(t, err)
			require.Equal(t, body, decoded)
		})
	}
}

func decodeBody(resp *fasthttp.Response, encoding string) ([]byte, error) {
	switch encoding {
	case "zstd":
		return resp.BodyUnzstd()
	case "gzip":
		return resp.BodyGunzip()
	case "deflate":
		return resp.BodyInflate()
	}

	return nil, io.ErrUnexpectedEOF
}
