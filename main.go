// fermo: stops running containers and starts them again through two webhooks.
// It remembers which ones it stopped, so on start it only restarts those and
// not the ones that were already stopped on purpose.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	ignore      = map[string]bool{}
	stateFile   = env("STATE_FILE", "/data/stopped.json")
	stopTimeout = env("STOP_TIMEOUT", "30")
	selfID, _   = os.Hostname()
	mu          sync.Mutex // one operation at a time

	docker = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", env("DOCKER_SOCKET", "/var/run/docker.sock"))
		},
	}}
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type container struct {
	ID    string   `json:"Id"`
	Names []string `json:"Names"`
}

func name(c container) string {
	if len(c.Names) > 0 {
		return strings.TrimPrefix(c.Names[0], "/")
	}
	return c.ID[:12]
}

// call performs a Docker API request; 204 and 304 (already stopped/started) are successes.
func call(method, path string, out any) error {
	req, _ := http.NewRequest(method, "http://docker"+path, nil)
	res, err := docker.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode != 304 {
		b, _ := io.ReadAll(res.Body)
		return fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return nil
}

func load() []string {
	var s []string
	if b, err := os.ReadFile(stateFile); err == nil {
		json.Unmarshal(b, &s)
	}
	return s
}

func save(s []string) error {
	if len(s) == 0 {
		if err := os.Remove(stateFile); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	os.MkdirAll(filepath.Dir(stateFile), 0o755)
	b, _ := json.Marshal(s)
	tmp := stateFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, stateFile)
}

// each runs f in parallel on every name and returns the successful ones and the errors.
func each(names []string, f func(string) error) (ok []string, errs []string) {
	ok, errs = []string{}, []string{}
	var m sync.Mutex
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			err := f(n)
			m.Lock()
			defer m.Unlock()
			if err != nil {
				errs = append(errs, err.Error())
			} else {
				ok = append(ok, n)
			}
		}(n)
	}
	wg.Wait()
	return
}

func stop() (map[string]any, error) {
	var running []container
	if err := call("GET", "/containers/json", &running); err != nil {
		return nil, err
	}
	var targets []string
	for _, c := range running {
		n := name(c)
		if ignore[n] || strings.HasPrefix(c.ID, selfID) {
			continue
		}
		targets = append(targets, n)
	}

	// The state is written before stopping: if the process dies halfway,
	// the list is not lost. It is merged with any previous state.
	prev := load()
	if err := save(union(prev, targets)); err != nil {
		return nil, err
	}
	ok, errs := each(targets, func(n string) error {
		return call("POST", "/containers/"+n+"/stop?t="+stopTimeout, nil)
	})
	failed := diff(targets, ok)
	if err := save(diff(union(prev, targets), failed)); err != nil {
		return nil, err
	}
	res := map[string]any{"stopped": ok, "errors": errs}
	if len(errs) > 0 {
		return res, fmt.Errorf("%d containers not stopped", len(errs))
	}
	return res, nil
}

func start() (map[string]any, error) {
	targets := load()
	ok, errs := each(targets, func(n string) error {
		err := call("POST", "/containers/"+n+"/start", nil)
		if err != nil && strings.Contains(err.Error(), ": 404 ") {
			return nil // container removed in the meantime: nothing to start
		}
		return err
	})
	// Only the ones that failed stay in the list, so a retry is possible.
	if err := save(diff(targets, ok)); err != nil {
		return nil, err
	}
	res := map[string]any{"started": ok, "errors": errs}
	if len(errs) > 0 {
		return res, fmt.Errorf("%d containers not started", len(errs))
	}
	return res, nil
}

func union(a, b []string) []string {
	return append(append([]string{}, a...), diff(b, a)...)
}

func diff(a, b []string) []string {
	skip := map[string]bool{}
	for _, x := range b {
		skip[x] = true
	}
	var out []string
	for _, x := range a {
		if !skip[x] {
			out = append(out, x)
		}
	}
	return out
}

func handler(action func() (map[string]any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "use POST", http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		t := time.Now()
		res, err := action()
		mu.Unlock()
		if res == nil {
			res = map[string]any{}
		}
		code := http.StatusOK
		if err != nil {
			code = http.StatusInternalServerError
			res["status"] = err.Error()
		} else {
			res["status"] = "ok"
		}
		log.Printf("%s %d in %s: %v", r.URL.Path, code, time.Since(t).Round(time.Millisecond), res)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(res)
	}
}

func main() {
	log.SetFlags(log.LstdFlags)
	for _, n := range strings.FieldsFunc(os.Getenv("IGNORE"), func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == ';'
	}) {
		ignore[strings.TrimPrefix(n, "/")] = true
	}

	prefix := ""
	if t := os.Getenv("TOKEN"); t != "" {
		prefix = "/" + t
	} else {
		log.Print("warning: TOKEN not set, the webhooks are open to anyone who can reach the port")
	}
	http.HandleFunc(prefix+"/stop", handler(stop))
	http.HandleFunc(prefix+"/start", handler(start))

	addr := ":" + env("PORT", "8080")
	log.Printf("fermo listening on %s, ignored: %d", addr, len(ignore))
	log.Fatal(http.ListenAndServe(addr, nil))
}
