package importer

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWebSnapshotPreservesRunsAndRemovesActiveContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/photo.png" {
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("image"))
			return
		}
		w.Write([]byte(`<html><head><title>Article</title></head><body><article><h1>Article</h1><p>Hello <strong>bold</strong> ` + strings.Repeat("paragraph ", 25) + `</p><img src="/photo.png"><a href="javascript:alert(1)" onclick="attack()">bad</a><script>attack()</script><iframe src="/evil"></iframe></article></body></html>`))
	}))
	defer server.Close()
	snapshot, meta, blocks, err := FetchWeb(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<script", "<iframe", "onclick=", "javascript:"} {
		if strings.Contains(snapshot, bad) {
			t.Fatalf("active content %s", bad)
		}
	}
	if !strings.Contains(snapshot, "data:image/png;base64,") || !strings.Contains(snapshot, "data-easyread-run=") || !strings.Contains(snapshot, "<strong>") {
		t.Fatal(snapshot)
	}
	if meta["source_type"] != "web" || len(blocks) < 3 {
		t.Fatalf("%v %v", meta, blocks)
	}
}

type webTransport func(*http.Request) (*http.Response, error)

func (f webTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebBodyScopeAndCode(t *testing.T) {
	code := strings.Repeat("例", 160)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<main><svg></svg></main><article hidden>`+strings.Repeat("hidden", 50)+`</article><article style="VISIBILITY: hidden">hidden</article><div translate="no"><pre><code>`+code+`</code></pre></div><script></script>`)
	}))
	defer source.Close()
	_, _, blocks, err := FetchWeb(context.Background(), source.URL)
	if err != nil || len(blocks) != 1 || obj(blocks[0])["en"] != "```\n"+code+"\n```" {
		t.Fatal(blocks, err)
	}
}

func TestSpaceFrameAndFinalSlug(t *testing.T) {
	const original = "https://huggingface.co/spaces/A/B_c"
	for _, suffix := range []string{".static.hf.space", ".hf.space"} {
		t.Run(suffix, func(t *testing.T) {
			frame := "https://a-b-c" + suffix + "/reader"
			final := "https://a-b-c.hf.space/body"
			old := HTTPClient
			defer func() { HTTPClient = old }()
			HTTPClient = &http.Client{Transport: webTransport(func(r *http.Request) (*http.Response, error) {
				var body string
				switch r.URL.String() {
				case original:
					body = `<iframe src="https://wrong.hf.space"></iframe><iframe src="` + frame + `"></iframe>`
				case frame:
					return &http.Response{StatusCode: 302, Header: http.Header{"Location": {final}}, Body: http.NoBody, Request: r}, nil
				case final:
					body = "<article>" + strings.Repeat("reading ", 25) + "</article>"
				default:
					return nil, fmt.Errorf("unexpected URL %s", r.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}
			_, meta, _, err := FetchWeb(context.Background(), original)
			if err != nil || meta["url"] != original || meta["source"] != original || meta["live_url"] != final || meta["venue"] != "huggingface.co" {
				t.Fatal(meta, err)
			}
			final = "https://other.hf.space/body"
			if _, _, _, err = FetchWeb(context.Background(), original); err == nil || !strings.Contains(err.Error(), "Space") {
				t.Fatal(err)
			}
		})
	}
}

func TestInteractiveWebSkipsAssetsAndRequiresHTTPS(t *testing.T) {
	var assets atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>redirect</html>") }))
	defer plain.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			io.WriteString(w, `<link rel="stylesheet" href="theme.css"><article><img src="pic.png">`+strings.Repeat("article ", 24)+"</article>")
		case "/redirect":
			http.Redirect(w, r, plain.URL, 302)
		default:
			assets.Add(1)
		}
	}))
	defer server.Close()
	old := HTTPClient
	HTTPClient = server.Client()
	defer func() { HTTPClient = old }()
	for _, raw := range []string{plain.URL, server.URL + "/redirect"} {
		if _, _, _, err := FetchWebWithOptions(context.Background(), raw, true); err == nil || !strings.Contains(err.Error(), "HTTPS") {
			t.Fatal(raw, err)
		}
	}
	snapshot, meta, _, err := FetchWebWithOptions(context.Background(), server.URL, true)
	if err != nil || meta["interactive"] != true || meta["live_url"] != server.URL || assets.Load() != 0 || !strings.Contains(snapshot, server.URL+"/theme.css") || !strings.Contains(snapshot, server.URL+"/pic.png") {
		t.Fatal(snapshot, meta, assets.Load(), err)
	}
}

func TestWebDetectsInteractiveControls(t *testing.T) {
	cases := []string{`<main><form><input type="range"></form></main>`, `<canvas></canvas>`, `<div role="slider"></div>`, `<d-figure><input></d-figure>`, `<article><select></select></article>`, `<input type="range"><select></select>`}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i, _ := strconv.Atoi(r.URL.Query().Get("i"))
		io.WriteString(w, "<p>"+strings.Repeat("article ", 24)+"</p>"+cases[i])
	}))
	defer server.Close()
	old := HTTPClient
	HTTPClient = server.Client()
	defer func() { HTTPClient = old }()
	for i, control := range cases {
		_, meta, _, err := FetchWeb(context.Background(), fmt.Sprintf("%s/?i=%d", server.URL, i))
		if err != nil || (meta["interactive"] == true) != (i < len(cases)-1) {
			t.Fatal(control, meta, err)
		}
	}
}
