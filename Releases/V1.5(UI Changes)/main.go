// My Pocket: a local pocket-money and inventory tracker.
// The window is a local web page served only to this computer (127.0.0.1).
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

//go:embed ui/index.html
var page []byte

//go:embed ui/themes.css
var themes []byte

// The same file is built into the .exe by rsrc_windows_amd64.syso.
//
//go:embed ui/icon.ico
var icon []byte

const preferredAddr = "127.0.0.1:47615"

var (
	mu            sync.Mutex // guards the fields below
	clients       int
	everConnected bool
	idleSince     = time.Now()

	fileMu   sync.Mutex // guards the data file
	dataFile string
)

func dataDir() (string, error) {
	if d := os.Getenv("MYPOCKET_DATA_DIR"); d != "" {
		return d, os.MkdirAll(d, 0o700)
	}
	base, err := os.UserConfigDir() // %APPDATA% on Windows
	if err != nil {
		return "", err
	}
	d := filepath.Join(base, "MyPocket")
	return d, os.MkdirAll(d, 0o700)
}

type doc = map[string]any

func load() (doc, error) {
	b, err := os.ReadFile(dataFile)
	if errors.Is(err, os.ErrNotExist) {
		return doc{"rev": float64(0)}, nil
	}
	if err != nil {
		return nil, err
	}
	var d doc
	if err := json.Unmarshal(b, &d); err != nil || d == nil {
		return nil, fmt.Errorf("the data file is damaged: %s (a previous copy is in data.json.bak)", dataFile)
	}
	return d, nil
}

// save writes through a temporary file so a crash cannot leave half a file.
func save(d doc) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(dataFile); err == nil {
		if err := os.WriteFile(dataFile+".bak", old, 0o600); err != nil {
			return err
		}
	}
	tmp := dataFile + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, dataFile)
}

func handleData(w http.ResponseWriter, r *http.Request, origin string) {
	fileMu.Lock()
	defer fileMu.Unlock()
	cur, err := load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		json.NewEncoder(w).Encode(cur)
	case http.MethodPut:
		if r.Header.Get("Origin") != origin || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var next doc
		if err := json.NewDecoder(io.LimitReader(r.Body, 20<<20)).Decode(&next); err != nil || next == nil {
			http.Error(w, "bad data", http.StatusBadRequest)
			return
		}
		have, _ := cur["rev"].(float64)
		got, _ := next["rev"].(float64)
		if have != got { // another window saved first
			http.Error(w, "out of date", http.StatusConflict)
			return
		}
		next["rev"] = have + 1
		if err := save(next); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(doc{"rev": have + 1})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// handleAlive is held open by each window, so the program knows when to quit.
func handleAlive(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		return
	}
	mu.Lock()
	clients++
	everConnected = true
	mu.Unlock()
	defer func() {
		mu.Lock()
		clients--
		idleSince = time.Now()
		mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		if _, err := fmt.Fprint(w, "retry: 2000\ndata: ok\n\n"); err != nil {
			return
		}
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

func quitWhenClosed() {
	for range time.Tick(2 * time.Second) {
		mu.Lock()
		idle := time.Since(idleSince)
		quit := clients == 0 && ((everConnected && idle > 30*time.Second) || idle > 3*time.Minute)
		mu.Unlock()
		if quit {
			fileMu.Lock() // never quit in the middle of a save
			os.Exit(0)
		}
	}
}

func openWindow(url string) error {
	if os.Getenv("MYPOCKET_NO_BROWSER") != "" {
		return nil
	}
	switch runtime.GOOS {
	case "windows":
		// Edge (built into Windows) or Chrome can show a page as a standalone app window.
		for _, rel := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
			for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
				if base := os.Getenv(env); base != "" {
					exe := filepath.Join(base, rel)
					if _, err := os.Stat(exe); err == nil {
						if exec.Command(exe, "--app="+url, "--window-size=1200,900").Start() == nil {
							return nil
						}
					}
				}
			}
		}
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func alreadyRunning() bool {
	c := http.Client{Timeout: 2 * time.Second}
	res, err := c.Get("http://" + preferredAddr + "/ping")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64))
	return string(b) == "mypocket"
}

func main() {
	dir, err := dataDir()
	if err != nil {
		showError("Cannot create the data folder:\n" + err.Error())
		return
	}
	dataFile = filepath.Join(dir, "data.json")

	ln, err := net.Listen("tcp", preferredAddr)
	if err != nil {
		if alreadyRunning() {
			if err := openWindow("http://" + preferredAddr + "/"); err != nil {
				showError("Open this address in your browser: http://" + preferredAddr)
			}
			return
		}
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			showError("Cannot start:\n" + err.Error())
			return
		}
	}
	host := ln.Addr().String()
	origin := "http://" + host

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(page)
	})
	mux.HandleFunc("/themes.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(themes)
	})
	mux.HandleFunc("/icon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Write(icon)
	})
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		idleSince = time.Now() // a new window is about to open
		everConnected = false
		mu.Unlock()
		io.WriteString(w, "mypocket")
	})
	mux.HandleFunc("/alive", handleAlive)
	mux.HandleFunc("/api/data", func(w http.ResponseWriter, r *http.Request) { handleData(w, r, origin) })
	mux.HandleFunc("/api/picture", func(w http.ResponseWriter, r *http.Request) { handleNewPicture(w, r, origin) })
	mux.HandleFunc("/api/picture/", handlePicture)
	mux.HandleFunc("/api/price", func(w http.ResponseWriter, r *http.Request) { handlePrice(w, r, origin) })

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host { // blocks other websites from reaching this program
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})

	cleanPictures()
	go quitWhenClosed()
	go func() {
		if err := openWindow(origin + "/"); err != nil {
			showError("Open this address in your browser: " + origin)
		}
	}()
	if os.Getenv("MYPOCKET_NO_BROWSER") != "" {
		fmt.Println(origin)
	}
	if err := http.Serve(ln, handler); err != nil {
		showError(err.Error())
	}
}
