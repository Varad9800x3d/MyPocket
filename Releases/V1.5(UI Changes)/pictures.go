// Item pictures. Each is kept as its own small file beside data.json, named
// after its contents, so the data file stays small and quick to save.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const maxPicture = 2 << 20 // the window shrinks pictures to far less than this

var (
	pictureName  = regexp.MustCompile(`^[0-9a-f]{32}\.(?:jpg|png|webp)$`)
	pictureKinds = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}
)

func pictureDir() string { return filepath.Join(filepath.Dir(dataFile), "pictures") }

// handleNewPicture stores an uploaded picture and replies with its name.
func handleNewPicture(w http.ResponseWriter, r *http.Request, origin string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Origin") != origin {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, maxPicture+1))
	if err != nil {
		http.Error(w, "The picture did not arrive.", http.StatusBadRequest)
		return
	}
	if len(b) > maxPicture {
		http.Error(w, "That picture is too large.", http.StatusRequestEntityTooLarge)
		return
	}
	// Go by what the bytes are, not by what the sender says they are.
	ext, ok := pictureKinds[http.DetectContentType(b)]
	if !ok {
		http.Error(w, "Only JPG, PNG and WebP pictures can be kept.", http.StatusUnsupportedMediaType)
		return
	}
	sum := sha256.Sum256(b)
	name := hex.EncodeToString(sum[:16]) + ext

	fileMu.Lock() // also stops the program quitting mid-write
	defer fileMu.Unlock()
	if err := writePicture(name, b); err != nil {
		http.Error(w, "The picture could not be saved: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"name": name})
}

func writePicture(name string, b []byte) error {
	if err := os.MkdirAll(pictureDir(), 0o700); err != nil {
		return err
	}
	path := filepath.Join(pictureDir(), name)
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func handlePicture(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/picture/")
	if r.Method != http.MethodGet || !pictureName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	b, err := os.ReadFile(filepath.Join(pictureDir(), name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(b))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable") // a name never changes its picture
	w.Write(b)
}

// cleanPictures deletes pictures that no item uses any more. It runs at
// start-up, when there is nothing left to undo, and does nothing if unsure.
func cleanPictures() {
	used := map[string]bool{}
	for _, file := range []string{dataFile, dataFile + ".bak"} {
		b, err := os.ReadFile(file)
		if file != dataFile && errors.Is(err, os.ErrNotExist) {
			continue
		}
		var d struct{ Items []struct{ Img string } }
		if err != nil || json.Unmarshal(b, &d) != nil {
			return // missing or damaged data: keep every picture
		}
		for _, i := range d.Items {
			used[i.Img] = true
		}
	}
	files, err := os.ReadDir(pictureDir())
	if err != nil {
		return
	}
	for _, f := range files {
		info, err := f.Info()
		if err == nil && pictureName.MatchString(f.Name()) && !used[f.Name()] && time.Since(info.ModTime()) > 24*time.Hour {
			os.Remove(filepath.Join(pictureDir(), f.Name()))
		}
	}
}
