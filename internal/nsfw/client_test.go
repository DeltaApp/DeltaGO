package nsfw

import (
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestScanSendsMultipartAndParsesResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/detect" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal(err)
		}
		reader := multipart.NewReader(r.Body, params["boundary"])
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if part.FormName() != "file" || part.FileName() != "test.jpg" {
			t.Fatalf("unexpected multipart part: %q %q", part.FormName(), part.FileName())
		}
		b, _ := io.ReadAll(part)
		if string(b) != "image-bytes" {
			t.Fatalf("unexpected bytes %q", b)
		}
		_, _ = io.WriteString(w, `{"nsfw":false,"decision":"allow","threshold":0.55,"max_explicit_score":0,"detections":[]}`)
	}))
	defer server.Close()

	client := New(server.URL, time.Second)
	got, err := client.Scan(context.Background(), "test.jpg", "image/jpeg", []byte("image-bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Decision != "allow" || got.NSFW {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestScanRejectsUnknownDecision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"decision":"maybe"}`)
	}))
	defer server.Close()
	_, err := New(server.URL, time.Second).Scan(context.Background(), "x.jpg", "image/jpeg", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "unknown decision") {
		t.Fatalf("expected unknown decision error, got %v", err)
	}
}
