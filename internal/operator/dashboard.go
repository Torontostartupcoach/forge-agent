package operator

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/logging"
	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

//go:embed dashboard/*
var dashboardFiles embed.FS

const dashboardRoot = "/dashboard/"
const cookieName = "forge_dashboard"
const sessionLifetime = 8 * time.Hour
const pageSize = 30

var dashboardTemplates = template.Must(template.New("dashboard").Funcs(template.FuncMap{
	"short": func(s string) string {
		if len(s) > 12 {
			return s[:12]
		}
		return s
	},
	"label": func(s string) string { return strings.ReplaceAll(s, "_", " ") },
	"money": func(m int64) string { return fmt.Sprintf("$%.6f", float64(m)/1e6) },
	"stamp": func(s string) string {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC().Format("Jan 2, 15:04:05 UTC")
		}
		return "—"
	},
	"span": elapsed,
	"endTime": func(j queue.Job) string {
		if terminal(j.State) {
			return j.UpdatedAt
		}
		return ""
	},
	"command": func(args []string) string {
		value, _ := json.Marshal(args)
		return logging.NewRedactor().Text(string(value))
	},
	"redact": logging.NewRedactor().Text,
	"hasCancel": func(state string) bool {
		switch state {
		case "queued", "preparing", "running", "verifying", "retry_wait", "blocked":
			return true
		}
		return false
	},
	"add": func(a, b int) int { return a + b },
}).ParseFS(dashboardFiles, "dashboard/*.html"))

type dashboard struct {
	store *queue.Store
	token string
}

type dashboardJob struct {
	queue.Job
	Repository       queue.Repository
	Name, Task, Mode string
	Usage            queue.UsageTotals
	UsageAvailable   bool
}

type dashboardPage struct {
	Campaigns                                            []queue.Campaign
	Title, View, CSRF, Error, Notice, Filter, Search     string
	Paused                                               bool
	Jobs                                                 []dashboardJob
	Total, Active, Waiting, Blocked, Complete, Cancelled int
	Page, Pages, Matching                                int
	Previous, Next                                       string
	Detail                                               dashboardJob
	Logs                                                 queue.JobLogs
	Events                                               []queue.JobEvent
	Proof                                                queue.ProofResponse
	HasProof                                             bool
	LogsError, ProofError                                string
}

func Dashboard(store *queue.Store, token string) http.Handler {
	d := dashboard{store: store, token: token}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dashboard/{$}", d.queuePage)
	mux.HandleFunc("GET /dashboard/login", d.loginPage)
	mux.HandleFunc("POST /dashboard/login", d.login)
	mux.HandleFunc("POST /dashboard/logout", d.logout)
	mux.HandleFunc("GET /dashboard/new", d.newPage)
	mux.HandleFunc("POST /dashboard/new", d.submit)
	mux.HandleFunc("POST /dashboard/repositories", d.register)
	mux.HandleFunc("GET /dashboard/jobs/{id}", d.detailPage)
	mux.HandleFunc("POST /dashboard/jobs/{id}/{action}", d.jobAction)
	mux.HandleFunc("POST /dashboard/queue/{action}", d.queueAction)
	mux.HandleFunc("GET /dashboard/jobs/{id}/proof", d.proofDownload)
	mux.HandleFunc("GET /dashboard/jobs/{id}/artifacts/{digest}", d.artifactDownload)
	mux.HandleFunc("GET /dashboard/style.css", d.asset("style.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /dashboard/live.js", d.asset("live.js", "text/javascript; charset=utf-8"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("X-Frame-Options", "DENY")
		if !loopbackHost(r.Host) {
			http.Error(w, "loopback host required", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && !sameOrigin(r) {
			http.Error(w, "cross-origin request denied", http.StatusForbidden)
			return
		}
		if r.URL.Path != "/dashboard/login" && r.URL.Path != "/dashboard/style.css" && r.URL.Path != "/dashboard/live.js" {
			if !d.authenticated(r) {
				if r.Method == http.MethodGet && r.URL.Query().Get("partial") != "1" && !strings.Contains(r.URL.Path, "/artifacts/") && !strings.HasSuffix(r.URL.Path, "/proof") {
					http.Redirect(w, r, "/dashboard/login", http.StatusSeeOther)
				} else {
					http.Error(w, "authentication required", http.StatusUnauthorized)
				}
				return
			}
			if r.Method == http.MethodPost {
				r.Body = http.MaxBytesReader(w, r.Body, maxBody)
				if r.ParseForm() != nil || !equal(r.PostForm.Get("csrf"), d.csrf(r)) {
					http.Error(w, "invalid form or CSRF token", http.StatusForbidden)
					return
				}
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func loopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return strings.EqualFold(host, "localhost") || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())
}

func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		return origin == scheme+"://"+r.Host
	}
	return true
}

func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func (d dashboard) sign(purpose, value string) string {
	mac := hmac.New(sha256.New, []byte(d.token))
	mac.Write([]byte(purpose + "\x00" + value))
	return hex.EncodeToString(mac.Sum(nil))
}
func (d dashboard) authenticated(r *http.Request) bool {
	if d.token == "" {
		return false
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	body, sig, found := strings.Cut(cookie.Value, ".")
	if !found || !equal(sig, d.sign("session", body)) {
		return false
	}
	expiry, nonce, found := strings.Cut(body, "-")
	if !found || len(nonce) != 32 {
		return false
	}
	seconds, err := strconv.ParseInt(expiry, 10, 64)
	return err == nil && time.Now().Unix() < seconds
}
func (d dashboard) csrf(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return d.sign("csrf", c.Value)
}
func (d dashboard) sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: cookieName, Value: value, Path: dashboardRoot, MaxAge: maxAge, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode}
}
func (d dashboard) loginPage(w http.ResponseWriter, r *http.Request) {
	if d.authenticated(r) {
		http.Redirect(w, r, dashboardRoot, http.StatusSeeOther)
		return
	}
	d.render(w, r, dashboardPage{Title: "Sign in", View: "login"}, 200)
}
func (d dashboard) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if r.ParseForm() != nil || d.token == "" || !equal(r.PostForm.Get("token"), d.token) {
		d.render(w, r, dashboardPage{Title: "Sign in", View: "login", Error: "Invalid operator credential."}, 401)
		return
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		http.Error(w, "session unavailable", 500)
		return
	}
	body := strconv.FormatInt(time.Now().Add(sessionLifetime).Unix(), 10) + "-" + hex.EncodeToString(nonce[:])
	http.SetCookie(w, d.sessionCookie(r, body+"."+d.sign("session", body), int(sessionLifetime.Seconds())))
	http.Redirect(w, r, dashboardRoot, http.StatusSeeOther)
}
func (d dashboard) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, d.sessionCookie(r, "", -1))
	http.Redirect(w, r, "/dashboard/login", http.StatusSeeOther)
}
func (d dashboard) asset(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := dashboardFiles.ReadFile("dashboard/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(b)
	}
}

func (d dashboard) render(w http.ResponseWriter, r *http.Request, p dashboardPage, code int) {
	p.CSRF = d.csrf(r)
	name := "layout"
	if r.URL.Query().Get("partial") == "1" && (p.View == "queue" || p.View == "detail") {
		name = p.View
	}
	var buf bytes.Buffer
	if err := dashboardTemplates.ExecuteTemplate(&buf, name, p); err != nil {
		http.Error(w, "dashboard unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}

func elapsed(start, end string) string {
	if start == "" {
		return "—"
	}
	a, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		return "—"
	}
	b := time.Now()
	if end != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, end); err == nil {
			b = parsed
		}
	}
	if b.Before(a) {
		return "—"
	}
	return b.Sub(a).Round(time.Second).String()
}
func terminal(state string) bool {
	return state == "blocked" || state == "completed" || state == "cancelled" || state == "failed"
}
func category(state string) string {
	switch state {
	case "preparing", "running", "verifying", "cancelling":
		return "active"
	case "queued", "retry_wait":
		return "waiting"
	case "blocked", "failed":
		return "blocked"
	case "completed":
		return "completed"
	case "cancelled":
		return "cancelled"
	}
	return "other"
}
func projectName(source string) string {
	if u, err := url.Parse(source); err == nil && u.Host != "" {
		return strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	}
	return filepath.Base(source)
}
func (d dashboard) jobRow(r *http.Request, job queue.Job, repo queue.Repository) dashboardJob {
	row := dashboardJob{Job: job, Repository: repo, Name: projectName(repo.Source), Task: "All tasks processed", Mode: "Approval only"}
	if job.CurrentTask < len(job.Plan.Tasks) && job.CurrentTask >= 0 {
		row.Task = job.Plan.Tasks[job.CurrentTask].ID
	}
	if job.Plan.LiveExecution {
		row.Mode = "Live OpenCode"
	} else if job.Plan.VerifiedSimulation {
		row.Mode = "Verified simulation"
	} else if job.Plan.Simulation {
		row.Mode = "Simulation"
	}
	usage, err := d.store.Usage(r.Context(), job.ID)
	row.Usage = usage
	row.UsageAvailable = err == nil && (job.Plan.LiveExecution || job.Plan.Simulation)
	return row
}
func (d dashboard) queuePage(w http.ResponseWriter, r *http.Request) {
	p := dashboardPage{Title: "Queue", View: "queue", Filter: r.URL.Query().Get("state"), Search: r.URL.Query().Get("q"), Page: 1}
	if p.Filter == "" {
		p.Filter = "all"
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && n > 0 {
		p.Page = n
	}
	jobs, err := d.store.Jobs(r.Context())
	if err != nil {
		d.failure(w, r, err)
		return
	}
	p.Campaigns, err = d.store.Campaigns(r.Context())
	if err != nil {
		d.failure(w, r, err)
		return
	}
	p.Paused, err = d.store.QueuePaused(r.Context())
	if err != nil {
		d.failure(w, r, err)
		return
	}
	repos := map[string]queue.Repository{}
	var matching []queue.Job
	for _, job := range jobs {
		p.Total++
		bucket := category(job.State)
		switch bucket {
		case "active":
			p.Active++
		case "waiting":
			p.Waiting++
		case "blocked":
			p.Blocked++
		case "completed":
			p.Complete++
		case "cancelled":
			p.Cancelled++
		}
		if p.Filter != "all" && p.Filter != bucket && p.Filter != job.State {
			continue
		}
		repo, ok := repos[job.RepositoryID]
		if !ok {
			repo, err = d.store.Repository(r.Context(), job.RepositoryID)
			if err != nil {
				d.failure(w, r, err)
				return
			}
			repos[job.RepositoryID] = repo
		}
		search := strings.ToLower(repo.Source + " " + job.Plan.Model + " " + job.ID + " " + job.State + " " + job.Reason)
		if p.Search != "" && !strings.Contains(search, strings.ToLower(p.Search)) {
			continue
		}
		matching = append(matching, job)
	}
	p.Matching = len(matching)
	p.Pages = max(1, (p.Matching+pageSize-1)/pageSize)
	p.Page = min(p.Page, p.Pages)
	for _, job := range matching[(p.Page-1)*pageSize : min(p.Page*pageSize, p.Matching)] {
		p.Jobs = append(p.Jobs, d.jobRow(r, job, repos[job.RepositoryID]))
	}
	pageURL := func(n int) string {
		return dashboardRoot + "?" + url.Values{"state": {p.Filter}, "q": {p.Search}, "page": {strconv.Itoa(n)}}.Encode()
	}
	if p.Page > 1 {
		p.Previous = pageURL(p.Page - 1)
	}
	if p.Page < p.Pages {
		p.Next = pageURL(p.Page + 1)
	}
	d.render(w, r, p, 200)
}
func (d dashboard) detailPage(w http.ResponseWriter, r *http.Request) {
	job, err := d.store.Job(r.Context(), r.PathValue("id"))
	if err != nil {
		d.failure(w, r, err)
		return
	}
	repo, err := d.store.Repository(r.Context(), job.RepositoryID)
	if err != nil {
		d.failure(w, r, err)
		return
	}
	p := dashboardPage{Title: projectName(repo.Source), View: "detail", Detail: d.jobRow(r, job, repo)}
	p.Logs, err = d.store.Logs(r.Context(), job.ID)
	if err != nil {
		p.LogsError = "Verification logs unavailable. Reconnect to retry."
	}
	p.Events, err = d.store.Events(r.Context(), job.ID)
	if err != nil {
		p.LogsError = "Activity unavailable. Reconnect to retry."
	}
	if job.Plan.RequiresVerification() {
		p.Proof, err = d.store.Proof(r.Context(), job.ID)
		p.HasProof = err == nil
		if err != nil {
			p.ProofError = "Proof unavailable. Reconnect to retry."
		}
	}
	d.render(w, r, p, 200)
}
func (d dashboard) failure(w http.ResponseWriter, r *http.Request, err error) {
	code, message := 500, "Queue operation failed. Try again."
	switch {
	case errors.Is(err, queue.ErrNotFound):
		code, message = 404, "The requested job or artifact was not found."
	case errors.Is(err, queue.ErrConflict):
		code, message = 409, logging.NewRedactor(d.token).Text(err.Error())
	case errors.Is(err, queue.ErrInvalid):
		code, message = 400, logging.NewRedactor(d.token).Text(err.Error())
	}
	d.render(w, r, dashboardPage{Title: "Operation failed", View: "error", Error: message}, code)
}
func (d dashboard) newPage(w http.ResponseWriter, r *http.Request) {
	d.render(w, r, dashboardPage{Title: "Submit work", View: "new", Notice: r.URL.Query().Get("registered")}, 200)
}
func (d dashboard) submit(w http.ResponseWriter, r *http.Request) {
	var request queue.SubmitRequest
	if r.PostForm.Get("confirm") != "yes" {
		d.failure(w, r, fmt.Errorf("%w: approval confirmation required", queue.ErrInvalid))
		return
	}
	if err := Decode(strings.NewReader(r.PostForm.Get("plan")), &request); err != nil {
		d.failure(w, r, err)
		return
	}
	job, err := d.store.Submit(r.Context(), request)
	if err != nil {
		d.failure(w, r, err)
		return
	}
	http.Redirect(w, r, dashboardRoot+"jobs/"+job.ID, http.StatusSeeOther)
}
func (d dashboard) register(w http.ResponseWriter, r *http.Request) {
	if r.PostForm.Get("confirm") != "yes" {
		d.failure(w, r, fmt.Errorf("%w: registration confirmation required", queue.ErrInvalid))
		return
	}
	var request queue.RegisterRequest
	if err := Decode(strings.NewReader(r.PostForm.Get("repository")), &request); err != nil {
		d.failure(w, r, err)
		return
	}
	repo, err := d.store.Register(r.Context(), request)
	if err != nil {
		d.failure(w, r, err)
		return
	}
	http.Redirect(w, r, "/dashboard/new?registered="+url.QueryEscape(repo.ID), http.StatusSeeOther)
}
func (d dashboard) queueAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if action != "pause" && action != "resume" {
		d.failure(w, r, queue.ErrNotFound)
		return
	}
	if r.PostForm.Get("confirm") != "yes" {
		d.failure(w, r, fmt.Errorf("%w: confirmation required", queue.ErrInvalid))
		return
	}
	if err := d.store.SetPaused(r.Context(), action == "pause"); err != nil {
		d.failure(w, r, err)
		return
	}
	http.Redirect(w, r, dashboardRoot, http.StatusSeeOther)
}
func (d dashboard) jobAction(w http.ResponseWriter, r *http.Request) {
	if r.PostForm.Get("confirm") != "yes" {
		d.failure(w, r, fmt.Errorf("%w: confirmation required", queue.ErrInvalid))
		return
	}
	id := r.PathValue("id")
	var err error
	switch r.PathValue("action") {
	case "cancel":
		_, err = d.store.Cancel(r.Context(), id)
	case "recover":
		_, err = d.store.Recover(r.Context(), id, true)
	default:
		err = queue.ErrNotFound
	}
	if err != nil {
		d.failure(w, r, err)
		return
	}
	http.Redirect(w, r, dashboardRoot+"jobs/"+id, http.StatusSeeOther)
}
func (d dashboard) proofDownload(w http.ResponseWriter, r *http.Request) {
	proof, err := d.store.Proof(r.Context(), r.PathValue("id"))
	if err != nil {
		d.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="forge-proof.json"`)
	respond(w, proof, nil)
}
func (d dashboard) artifactDownload(w http.ResponseWriter, r *http.Request) {
	data, err := d.store.Artifact(r.Context(), r.PathValue("id"), r.PathValue("digest"))
	if err != nil {
		d.failure(w, r, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="forge-artifact-`+r.PathValue("digest")+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}
