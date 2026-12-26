package pubtxt

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStaticContentServesEmbeddedAssets(t *testing.T) {
	srv := httptest.NewServer(http.FileServer(http.FS(Content)))
	defer srv.Close()

	for _, path := range []string{"/index.html", "/app.js"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("get %s: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if len(body) == 0 {
			t.Fatalf("%s body is empty", path)
		}
	}

	// The root falls back to index.html.
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("get /: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read /: %v", err)
	}
	if !strings.Contains(string(body), "<!DOCTYPE html>") {
		t.Fatalf("/ does not serve index.html")
	}
}
