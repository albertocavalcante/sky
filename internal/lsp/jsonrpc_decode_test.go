package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestDecodeRequest(t *testing.T) {
	describe := func(req *Request, err error) string {
		id := func(raw *json.RawMessage) string {
			if raw == nil {
				return "none"
			}
			return string(*raw)
		}
		var bad *errBadBody
		switch {
		case errors.As(err, &bad):
			return fmt.Sprintf("error %d, id %s", bad.code, id(bad.id))
		case err != nil:
			return err.Error()
		case req == nil:
			return "response"
		default:
			return fmt.Sprintf("%s, id %s, params %s", req.Method, id(req.ID), string(req.Params))
		}
	}
	for body, want := range map[string]string{
		`{"jsonrpc":"2.0","id":1,"method":"m","params":{"a":[1]}}`: `m, id 1, params {"a":[1]}`,
		`{"jsonrpc":"2.0","id":"x","method":"m"}`:                  `m, id "x", params `,
		`{"jsonrpc":"2.0","method":"m","params":null}`:             `m, id none, params null`,
		`{"jsonrpc":"2.0","id":1,"result":null}`:                   `response`,
		`{"jsonrpc":"2.0","id":1,"error":{}}`:                      `response`,
		`{"id":1,"result":1}`:                                      `response`, // whatever its version
		// The id of a bad request is returned whenever it can be read.
		`{"id":1,`:                                 `error -32700, id none`,
		`[]`:                                       `error -32600, id none`,
		`{"id":1,"method":"m"}`:                    `error -32600, id 1`,
		`{"jsonrpc":2,"id":1,"result":1}`:          `error -32600, id 1`,
		`{"jsonrpc":"2.0","id":1,"method":5}`:      `error -32600, id 1`,
		`{"jsonrpc":"2.0","id":1,"method":null}`:   `error -32600, id 1`,
		`{"jsonrpc":"2.0","id":1,"method":""}`:     `error -32600, id 1`,
		`{"jsonrpc":"2.0","id":1}`:                 `error -32600, id 1`,
		`{"jsonrpc":"2.0","id":null,"method":"m"}`: `error -32600, id none`,
		`{"jsonrpc":"2.0","id":{},"method":"m"}`:   `error -32600, id none`,
	} {
		if got := describe(decodeRequest([]byte(body))); got != want {
			t.Errorf("%s: got %s, want %s", body, got, want)
		}
	}
}

// BenchmarkDecodeRequest decodes an edit, which carries the whole document.
func BenchmarkDecodeRequest(b *testing.B) {
	for _, size := range []int{200 << 10, 1 << 20} {
		b.Run(fmt.Sprintf("bytes=%d", size), func(b *testing.B) {
			line := "cc_library(name = \"x\", srcs = [\"x.cc\"])\n"
			text, err := json.Marshal(strings.Repeat(line, size/len(line)))
			if err != nil {
				b.Fatal(err)
			}
			body := []byte(`{"jsonrpc":"2.0","method":"textDocument/didChange","params":{"contentChanges":[{"text":` + string(text) + `}]}}`)
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				if _, err := decodeRequest(body); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
