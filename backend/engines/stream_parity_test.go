package engines

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestThinkTagsEveryChunkBoundary(t *testing.T) {
	input := "前文<think>不应显示</think>回答<think>第二次思考</think>后文"
	for i := 0; i <= len(input); i++ {
		f := thinkFilter{}
		got := f.Push(input[:i]) + f.Push(input[i:]) + f.Finish()
		if got != "前文回答后文" {
			t.Fatal(i, got)
		}
	}
	f := thinkFilter{}
	var got strings.Builder
	for _, r := range input {
		got.WriteString(f.Push(string(r)))
	}
	got.WriteString(f.Finish())
	if got.String() != "前文回答后文" {
		t.Fatal(got.String())
	}
}
func TestUnclosedThinkHiddenPlainAnglesRemain(t *testing.T) {
	for _, tc := range []struct {
		chunks []string
		want   string
	}{{[]string{"答", "<think>私密", "内容"}, "答"}, {[]string{"x <", " y", "<thi"}, "x < y<thi"}} {
		f := thinkFilter{}
		var b strings.Builder
		for _, s := range tc.chunks {
			b.WriteString(f.Push(s))
		}
		b.WriteString(f.Finish())
		if b.String() != tc.want {
			t.Fatal(b.String())
		}
	}
}
func TestSSEFramingAndInvalidEvents(t *testing.T) {
	delta := `data: {"choices":[{"delta":{"content":"ok"}}]}`
	stop := `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`
	cases := []struct {
		name, payload string
		ok            bool
	}{{"multiline-comments", ": ping\r\nevent: message\r\ndata: {\"choices\": [\r\ndata: {\"delta\": {\"content\": \"ok\"},\"finish_reason\":\"stop\"}]}\r\n\r\ndata: [DONE]\r\n\r\n", true}, {"relay", delta + "\n" + stop + "\ndata: [DONE]\n", true}, {"no-final-blank", delta + "\n\n" + stop + "\n", true}, {"no-final-newline", delta + "\n\n" + stop, true}, {"done-without-finish", delta + "\n\ndata: [DONE]\n\n", false}, {"broken", "data: broken\n\ndata: [DONE]\n\n", false}, {"null", delta + "\n\ndata: null\n\ndata: [DONE]\n\n", false}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, tc.payload)
			}))
			defer s.Close()
			var b strings.Builder
			_, e := Stream(context.Background(), Object{"engine": "openai", "openai": Object{"base_url": s.URL, "model": "test"}}, "p", "", nil, func(s string) error { b.WriteString(s); return nil })
			if (e == nil) != tc.ok {
				t.Fatal(e)
			}
			if tc.ok && b.String() != "ok" {
				t.Fatal(b.String())
			}
		})
	}
}
func TestSSETerminalFailuresNoRetry(t *testing.T) {
	for _, api := range []string{"chat", "responses"} {
		ends := []string{`{"choices":[{"finish_reason":"length"}]}`, `{"choices":[{"finish_reason":"content_filter"}]}`, `{"error":{"message":"secret"}}`, ""}
		first := `{"choices":[{"delta":{"content":"partial"}}]}`
		if api == "responses" {
			first = `{"type":"response.output_text.delta","delta":"partial"}`
			ends = []string{`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`, `{"type":"response.failed","response":{"error":{"message":"secret"}}}`, `{"type":"error","message":"secret"}`, ""}
		}
		for i, end := range ends {
			t.Run(fmt.Sprintf("%s-%d", api, i), func(t *testing.T) {
				var calls atomic.Int32
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\n", first)
					if end != "" {
						fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", end)
					}
				}))
				defer s.Close()
				_, e := Stream(context.Background(), Object{"engine": "openai", "openai": Object{"base_url": s.URL, "model": "test", "api": api, "api_key": "secret"}}, "p", "", nil, func(string) error { return nil })
				if e == nil || strings.Contains(e.Error(), "secret") || calls.Load() != 1 {
					t.Fatal(e, calls.Load())
				}
			})
		}
	}
}
func TestExplicitStreamRejectionFallsBackOnce(t *testing.T) {
	for _, api := range []string{"chat", "responses"} {
		t.Run(api, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var body Object
				json.NewDecoder(r.Body).Decode(&body)
				if n == 1 {
					if body["stream"] != true {
						t.Error("not streaming")
					}
					http.Error(w, "stream is not supported", 400)
					return
				}
				if n != 2 || body["stream"] != nil || body["stream_options"] != nil {
					t.Error("unsafe repeated fallback", body)
				}
				if api == "chat" {
					fmt.Fprint(w, `{"choices":[{"message":{"content":"<think>hidden</think>complete"},"finish_reason":"stop"}]}`)
				} else {
					fmt.Fprint(w, `{"status":"completed","output_text":"<think>hidden</think>complete"}`)
				}
			}))
			defer s.Close()
			var b strings.Builder
			_, e := Stream(context.Background(), Object{"engine": "openai", "openai": Object{"base_url": s.URL, "model": "test", "api": api}}, "p", "", nil, func(s string) error { b.WriteString(s); return nil })
			if e != nil || calls.Load() != 2 || b.String() != "complete" {
				t.Fatal(e, calls.Load(), b.String())
			}
		})
	}
}
func TestAuthFailureNeverUsesStreamFallback(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "stream is not supported", 401)
	}))
	defer s.Close()
	_, e := Stream(context.Background(), Object{"engine": "openai", "openai": Object{"base_url": s.URL, "model": "test"}}, "p", "", nil, func(string) error { return nil })
	if e == nil || calls.Load() != 1 {
		t.Fatal(e, calls.Load())
	}
}

func TestCaseInsensitiveSSEContentType(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "Text/Event-Stream; charset=utf-8")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"live\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer s.Close()
	var chunks []string
	_, e := Stream(context.Background(), Object{"engine": "openai", "openai": Object{"base_url": s.URL, "model": "test"}}, "p", "", nil, func(s string) error {
		chunks = append(chunks, s)
		return nil
	})
	if e != nil || strings.Join(chunks, "") != "live" || len(chunks) != 1 {
		t.Fatalf("chunks=%v err=%v", chunks, e)
	}
}

func TestCodexAndAgyIncrementalStreamingNoDuplication(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell fake executable fixture")
	}
	t.Run("codex-updated-and-completed", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "codex")
		script := "#!/bin/sh\ncat >/dev/null\n" +
			"printf '%s\\n' '{\"type\":\"item.updated\",\"item\":{\"id\":\"m1\",\"type\":\"agent_message\",\"text\":\"Hello\"}}'\n" +
			"printf '%s\\n' '{\"type\":\"item.updated\",\"item\":{\"id\":\"m1\",\"type\":\"agent_message\",\"text\":\"Hello world\"}}'\n" +
			"printf '%s\\n' '{\"type\":\"item.completed\",\"item\":{\"id\":\"m1\",\"type\":\"agent_message\",\"text\":\"Hello world\"}}'\n"
		if err := os.WriteFile(p, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		var chunks []string
		var streamed strings.Builder
		got, _, err := cliRun(context.Background(), Object{"engine": "codex", "codex": Object{"command": p}}, "prompt", "", nil, func(s string) error {
			chunks = append(chunks, s)
			streamed.WriteString(s)
			return nil
		})
		if err != nil || got != "Hello world" || streamed.String() != "Hello world" || len(chunks) != 2 {
			t.Fatalf("got=%q streamed=%q chunks=%v err=%v", got, streamed.String(), chunks, err)
		}
	})
	t.Run("codex-delta-and-completed", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "codex")
		script := "#!/bin/sh\ncat >/dev/null\n" +
			"printf '%s\\n' '{\"type\":\"item.agent_message.delta\",\"item_id\":\"m1\",\"delta\":\"Hello\"}'\n" +
			"printf '%s\\n' '{\"type\":\"item.agent_message.delta\",\"item_id\":\"m1\",\"delta\":\" world\"}'\n" +
			"printf '%s\\n' '{\"type\":\"item.completed\",\"item\":{\"id\":\"m1\",\"type\":\"agent_message\",\"text\":\"Hello world\"}}'\n"
		if err := os.WriteFile(p, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		var chunks []string
		got, _, err := cliRun(context.Background(), Object{"engine": "codex", "codex": Object{"command": p}}, "prompt", "", nil, func(s string) error {
			chunks = append(chunks, s)
			return nil
		})
		if err != nil || got != "Hello world" || strings.Join(chunks, "") != "Hello world" || len(chunks) != 2 {
			t.Fatalf("got=%q chunks=%v err=%v", got, chunks, err)
		}
	})
	t.Run("agy-assistant-and-result", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "agy")
		script := "#!/bin/sh\ncat >/dev/null\n" +
			"printf '%s\\n' '{\"event\":\"assistant\",\"text\":\"Hello\"}'\n" +
			"printf '%s\\n' '{\"event\":\"assistant\",\"text\":\"Hello world\"}'\n" +
			"printf '%s\\n' '{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"Hello world\"}}'\n"
		if err := os.WriteFile(p, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		var chunks []string
		got, _, err := cliRun(context.Background(), Object{"engine": "agy", "agy": Object{"command": p}}, "prompt", "", nil, func(s string) error {
			chunks = append(chunks, s)
			return nil
		})
		if err != nil || got != "Hello world" || strings.Join(chunks, "") != "Hello world" || len(chunks) != 2 {
			t.Fatalf("got=%q chunks=%v err=%v", got, chunks, err)
		}
	})
}

func TestCodexChatStagesRegularExtractTxtWithoutSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shell fake executable fixture")
	}
	cwd := t.TempDir()
	extractDir := filepath.Join(cwd, "extract")
	if err := os.MkdirAll(extractDir, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(cwd, "paper.json"), []byte(`{"blocks":[]}`), 0600)
	_ = os.WriteFile(filepath.Join(extractDir, "page-001.txt"), []byte("Page 1 body"), 0600)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(secret, []byte("SECRET"), 0600)
	_ = os.Symlink(secret, filepath.Join(extractDir, "page-002.txt"))

	p := filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\ncat >/dev/null\n" +
		"if [ -f extract/page-001.txt ] && [ ! -e extract/page-002.txt ]; then\n" +
		"  printf '%s\\n' '{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"ok\"}}'\n" +
		"else\n" +
		"  printf '%s\\n' '{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"bad\"}}'\n" +
		"fi\n"
	_ = os.WriteFile(p, []byte(script), 0700)
	got, _, err := cliRun(context.Background(), Object{"engine": "codex", "codex": Object{"command": p, "_chat": true}}, "question", cwd, nil, nil)
	if err != nil || got != "ok" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}
