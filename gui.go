package main

// Оконный режим: локальный HTTP-сервер (только 127.0.0.1, со случайным токеном)
// + окно Microsoft Edge/Chrome в режиме приложения (--app), без вкладок и адресной строки.

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html
var indexHTML string

//go:embed web/i18n.js
var i18nJS string

var guiLangs = map[string]bool{"en": true, "ru": true, "uk": true, "es": true, "fr": true, "de": true, "pt": true, "zh": true, "ar": true}

// Внешние ссылки открываются только из этого списка (официальные сайты).
var helpURLs = map[string]string{
	"hwinfo":      "https://www.hwinfo.com/download/",
	"afterburner": "https://www.msi.com/Landing/afterburner/graphics-cards",
}

type guiSettings struct {
	Lang string `json:"lang"`
}

type guiServer struct {
	eng      *Engine
	token    string
	host     string
	setPath  string
	mu       sync.Mutex
	settings guiSettings
	lastPing time.Time
	byeAt    time.Time
	initErr  string
}

func (s *guiServer) loadSettings() {
	b, err := os.ReadFile(s.setPath)
	if err == nil {
		json.Unmarshal(b, &s.settings)
	}
}

func (s *guiServer) saveSettings() {
	b, _ := json.MarshalIndent(s.settings, "", "  ")
	os.WriteFile(s.setPath, b, 0o600)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// guard: защита от чужих страниц в браузере и DNS-rebinding
func (s *guiServer) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Host != s.host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		tok := r.Header.Get("X-Token")
		if tok == "" {
			tok = r.URL.Query().Get("t")
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h(w, r)
	}
}

func (s *guiServer) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.guard(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; connect-src 'self'")
		page := strings.Replace(indexHTML, "{{TOKEN}}", s.token, 1)
		page = strings.Replace(page, "{{VERSION}}", version, -1)
		page = strings.Replace(page, "/*I18N*/", i18nJS, 1)
		fmt.Fprint(w, page)
	}))
	mux.HandleFunc("/api/info", s.guard(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		lang := s.settings.Lang
		s.mu.Unlock()
		writeJSON(w, map[string]any{
			"version": version, "lang": lang, "cores": runtime.NumCPU(), "charset": charset,
			"gpu": s.eng.Status().GPU, "outFile": s.eng.outFile, "initError": s.initErr, "logFile": logPath(),
			"priceTable": priceTable, "priceCap": nymSupply,
		})
	}))
	mux.HandleFunc("/api/lang", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req guiSettings
		if json.NewDecoder(r.Body).Decode(&req) == nil && guiLangs[req.Lang] {
			s.mu.Lock()
			s.settings.Lang = req.Lang
			s.saveSettings()
			s.mu.Unlock()
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/start", s.guard(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		var j Job
		if err := json.NewDecoder(r.Body).Decode(&j); err != nil {
			writeJSON(w, map[string]any{"error": "bad request"})
			return
		}
		j.Regex, j.Passphrase, j.Path = "", "", defaultPath
		if j.Count > 1000 {
			j.Count = 1000
		}
		if err := s.eng.Start(j); err != nil {
			var pr *payRequired
			if errors.As(err, &pr) {
				writeJSON(w, map[string]any{"error": "payment", "order": pr.Order, "payAddress": payAddress,
					"perAddr": priceFirstNYM(pr.Order.Chars, pr.Order.Regex != "").String(), "total": pr.Order.Total().String()})
				return
			}
			var pe *patternError
			if errors.As(err, &pe) {
				writeJSON(w, map[string]any{"error": "pattern", "field": pe.Field, "bad": pe.Bad})
				return
			}
			var we *wordlistError
			if errors.As(err, &we) {
				writeJSON(w, map[string]any{"error": "wordlist", "url": wordlistURL, "dir": exeDir()})
				return
			}
			if errors.Is(err, errBusy) {
				writeJSON(w, map[string]any{"error": "busy"})
				return
			}
			writeJSON(w, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/stop", s.guard(func(w http.ResponseWriter, r *http.Request) {
		s.eng.Stop()
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/status", s.guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.eng.Status())
	}))
	mux.HandleFunc("/api/ping", s.guard(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.lastPing = time.Now()
		s.byeAt = time.Time{}
		s.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/bye", s.guard(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.byeAt = time.Now()
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("/api/gpu/retry", s.guard(func(w http.ResponseWriter, r *http.Request) {
		s.eng.RetryGPU()
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/log", s.guard(func(w http.ResponseWriter, r *http.Request) {
		openFolder(logPath())
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/pay/check", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Code string `json:"code"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		o, err := s.eng.CheckPayment(req.Code)
		res := map[string]any{"order": o, "paid": o != nil && o.Paid()}
		if err != nil {
			res["error"] = err.Error()
			res["underpaid"] = strings.HasPrefix(err.Error(), "underpaid")
		}
		writeJSON(w, res)
	}))
	mux.HandleFunc("/api/openurl", s.guard(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key string `json:"key"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if u, ok := helpURLs[req.Key]; ok {
			openDefaultBrowser(u)
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/open", s.guard(func(w http.ResponseWriter, r *http.Request) {
		openFolder(s.eng.outFile)
		writeJSON(w, map[string]any{"ok": true})
	}))
	return mux
}

func openFolder(file string) {
	switch runtime.GOOS {
	case "windows":
		if _, err := os.Stat(file); err == nil {
			exec.Command("explorer", "/select,", file).Start()
		} else {
			exec.Command("explorer", filepath.Dir(file)).Start()
		}
	case "darwin":
		exec.Command("open", filepath.Dir(file)).Start()
	default:
		exec.Command("xdg-open", filepath.Dir(file)).Start()
	}
}

// findAppBrowser ищет Edge (есть в каждой Windows 10/11) или Chrome.
func findAppBrowser() string {
	var cands []string
	if runtime.GOOS == "windows" {
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			cands = append(cands,
				filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(base, `Google\Chrome\Application\chrome.exe`))
		}
	} else {
		cands = []string{"/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser", "/usr/bin/microsoft-edge"}
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func openDefaultBrowser(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

func runGUI() {
	defer func() {
		if r := recover(); r != nil {
			logf("panic: %v", r)
			showMessage("Nym Vanity", fmt.Sprintf("Unexpected error / Непредвиденная ошибка:\n%v\n\nLog / Журнал: %s", r, logPath()))
		}
	}()
	initTable()
	srv := &guiServer{}
	if err := selfTest(); err != nil {
		showMessage("Nym Vanity", "Self-test failed / Самопроверка не пройдена:\n"+err.Error())
		return
	}
	srv.eng = NewEngine(resultsFilePath(), wordlistPath())
	go srv.eng.InitGPU()
	srv.setPath = filepath.Join(dataDir(), "nym_vanity_settings.json")
	srv.loadSettings()

	tb := make([]byte, 24)
	rand.Read(tb)
	srv.token = hex.EncodeToString(tb)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		showMessage("Nym Vanity", "Cannot start local server: "+err.Error())
		return
	}
	srv.host = ln.Addr().String()
	url := "http://" + srv.host + "/?t=" + srv.token
	hs := &http.Server{Handler: srv.routes(), ReadHeaderTimeout: 10 * time.Second}
	go hs.Serve(ln)

	srv.lastPing = time.Now()
	var browser *exec.Cmd
	if f := os.Getenv("NYMVANITY_URLFILE"); f != "" { // для автотестов: без окна
		os.WriteFile(f, []byte(url), 0o600)
		select {}
	}
	if b := findAppBrowser(); b != "" {
		profile := filepath.Join(os.TempDir(), "NymVanityWindow")
		if cfg, err := os.UserCacheDir(); err == nil {
			profile = filepath.Join(cfg, "NymVanity", "window")
		}
		browser = exec.Command(b, "--app="+url, "--user-data-dir="+profile,
			"--window-size=1240,860", "--no-first-run", "--no-default-browser-check",
			"--disable-background-timer-throttling", "--disable-renderer-backgrounding",
			"--disable-backgrounding-occluded-windows", "--disable-features=Translate,msEdgeSidebarV2")
		if err := browser.Start(); err != nil {
			browser = nil
		}
	}
	if browser == nil {
		if err := openDefaultBrowser(url); err != nil {
			showMessage("Nym Vanity", "Open this address in a browser:\n"+url)
		}
	}

	browserExited := make(chan struct{})
	if browser != nil {
		go func() { browser.Wait(); close(browserExited) }()
	}
	started := time.Now()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for range t.C {
		select {
		case <-browserExited:
			if time.Since(started) > 8*time.Second {
				goto exit
			}
			browserExited = nil // процесс передал окно другому — следим по пингам
		default:
		}
		srv.mu.Lock()
		bye, last := srv.byeAt, srv.lastPing
		srv.mu.Unlock()
		if !bye.IsZero() && time.Since(bye) > 4*time.Second {
			break
		}
		if time.Since(last) > 120*time.Second {
			break
		}
	}
exit:
	logf("window closed — exiting")
	srv.eng.Shutdown()
	if browser != nil && browser.Process != nil {
		browser.Process.Kill()
	}
	srv.eng.Wait()
}
