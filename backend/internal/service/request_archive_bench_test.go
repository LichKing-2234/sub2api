//go:build unit

package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// BenchmarkRequestArchiveEncode measures one archived request whose body is ~2 MB
// of this package's own source code: lots of "token", "secret" and "key" words,
// which is close to the worst case for the redaction scan.
func BenchmarkRequestArchiveEncode(b *testing.B) {
	var text bytes.Buffer
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		data, _ := os.ReadFile(f)
		text.Write(data)
		if text.Len() > 2<<20 {
			break
		}
	}
	item := map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": text.String()}}}
	body, err := json.Marshal(map[string]any{"model": "gpt-5.5", "input": []any{item}})
	if err != nil {
		b.Fatal(err)
	}
	header := http.Header{"User-Agent": {"codex_cli_rs/0.170.0"}, "Content-Type": {"application/json"}, "Authorization": {"Bearer x"}}
	zw, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(4<<20))
	var out, line bytes.Buffer
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := &RequestArchiveRecord{Version: 1, Transport: "http", Method: "POST", Path: "/v1/responses", body: body, BodyBytes: len(body)}
		rec.SetHeader(header, true)
		line.Reset()
		if err := encodeRequestArchiveLine(rec, &line); err != nil {
			b.Fatal(err)
		}
		out.Reset()
		zw.Reset(&out)
		_, _ = zw.Write(line.Bytes())
		_ = zw.Close()
	}
	b.StopTimer()
	b.ReportMetric(float64(len(body))/float64(out.Len()), "zstd_ratio")
}
