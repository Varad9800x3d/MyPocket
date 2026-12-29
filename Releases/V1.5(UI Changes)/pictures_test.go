package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPictureUploadAndRead(t *testing.T) {
	dataFile = filepath.Join(t.TempDir(), "data.json")
	const origin = "http://127.0.0.1:47615"
	var good bytes.Buffer
	png.Encode(&good, image.NewRGBA(image.Rect(0, 0, 3, 3)))

	send := func(from string, body []byte) (int, string) {
		r := httptest.NewRequest("POST", "/api/picture", bytes.NewReader(body))
		r.Header.Set("Origin", from)
		r.Header.Set("Content-Type", "image/png") // the claim is not trusted
		w := httptest.NewRecorder()
		handleNewPicture(w, r, origin)
		var out struct{ Name string }
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Name
	}
	code, name := send(origin, good.Bytes())
	if code != 200 || !pictureName.MatchString(name) {
		t.Fatal(code, name)
	}
	for what, c := range map[string]struct {
		from string
		body []byte
		want int
	}{
		"other website": {"https://evil.example", good.Bytes(), 403},
		"a web page":    {origin, []byte("<html><script>alert(1)</script>"), 415},
		"svg":           {origin, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 415},
		"too large":     {origin, append(good.Bytes(), make([]byte, maxPicture)...), 413},
	} {
		if code, _ := send(c.from, c.body); code != c.want {
			t.Error(what, code)
		}
	}

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handlePicture(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	if w := get("/api/picture/" + name); w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), good.Bytes()) {
		t.Error("read back:", w.Code, w.Header())
	}
	os.WriteFile(dataFile, []byte(`{}`), 0o600)
	for _, p := range []string{"/api/picture/../data.json", "/api/picture/%2e%2e%2fdata.json", "/api/picture/data.json", "/api/picture/"} {
		if w := get(p); w.Code != 404 {
			t.Error(p, w.Code)
		}
	}
}

func TestCleanPictures(t *testing.T) {
	dir := t.TempDir()
	dataFile = filepath.Join(dir, "data.json")
	name := func(c string) string { return string(bytes.Repeat([]byte(c), 32)) + ".webp" }
	used, previous, orphan, recent := name("a"), name("b"), name("c"), name("d")
	old := time.Now().Add(-48 * time.Hour)
	reset := func() {
		for _, n := range []string{used, previous, orphan, recent} {
			if err := writePicture(n, []byte("x")); err != nil {
				t.Fatal(err)
			}
			if n != recent {
				os.Chtimes(filepath.Join(pictureDir(), n), old, old)
			}
		}
		os.WriteFile(filepath.Join(pictureDir(), "mine.txt"), []byte("x"), 0o600)
	}
	left := func() (n int) {
		files, _ := os.ReadDir(pictureDir())
		return len(files)
	}

	// Unsure means delete nothing: no data file, or a damaged one.
	reset()
	cleanPictures()
	if left() != 5 {
		t.Fatal("deleted without a data file")
	}
	os.WriteFile(dataFile, []byte(`{"items":[`), 0o600)
	cleanPictures()
	if left() != 5 {
		t.Fatal("deleted with a damaged data file")
	}

	os.WriteFile(dataFile, []byte(`{"items":[{"name":"x","img":"`+used+`"}]}`), 0o600)
	os.WriteFile(dataFile+".bak", []byte(`{"items":[{"img":"`+previous+`"}]}`), 0o600)
	cleanPictures()
	for n, want := range map[string]bool{used: true, previous: true, orphan: false, recent: true, "mine.txt": true} {
		_, err := os.Stat(filepath.Join(pictureDir(), n))
		if (err == nil) != want {
			t.Error(n[:4], "kept:", err == nil, "want", want)
		}
	}
}
