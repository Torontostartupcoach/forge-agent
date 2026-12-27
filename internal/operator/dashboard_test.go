package operator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
	"github.com/Torontostartupcoach/forge-agent/internal/worker"
)

func TestDashboardWorkflow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := t.TempDir()
	store, err := queue.Open(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	token, err := Token(data)
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(store, token)
	var session *http.Cookie
	call := func(method, path string, form url.Values, withSession bool, origin string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost:8090"+path, strings.NewReader(form.Encode()))
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if withSession {
			r.AddCookie(session)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s status %d want %d: %.1000s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	call("GET", "/dashboard/", nil, false, "", 303)
	call("GET", "/dashboard/?partial=1", nil, false, "", 401)
	call("GET", "/dashboard/jobs/unknown/proof", nil, false, "", 401)
	call("GET", "/dashboard/jobs/unknown/artifacts/unknown", nil, false, "", 401)
	call("GET", "/dashboard/login", nil, false, "", 200)
	call("POST", "/dashboard/login", url.Values{"token": {"invalid"}}, false, "", 401)
	call("POST", "/dashboard/login", url.Values{"token": {token}}, false, "http://evil.invalid", 403)
	response := call("POST", "/dashboard/login", url.Values{"token": {token}}, false, "http://localhost:8090", 303)
	cookies := response.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("session cookie missing: %v", cookies)
	}
	session = cookies[0]
	if !session.HttpOnly || session.SameSite != http.SameSiteStrictMode || session.Path != dashboardRoot || strings.Contains(session.Value, token) {
		t.Fatal("unsafe browser session cookie")
	}
	forged := *session
	forged.Value += "bad"
	saved := session
	session = &forged
	call("GET", "/dashboard/?partial=1", nil, true, "", 401)
	session = saved
	page := call("GET", "/dashboard/", nil, true, "", 200)
	if !strings.Contains(page.Body.String(), "No jobs submitted") || strings.Contains(page.Body.String(), token) || page.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("empty page or security headers missing")
	}
	csrf := dashboard{store, token}.sign("csrf", session.Value)
	call("POST", "/dashboard/queue/pause", url.Values{"csrf": {"bad"}, "confirm": {"yes"}}, true, "", 403)
	call("POST", "/dashboard/queue/pause", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, true, "http://evil.invalid", 403)
	call("POST", "/dashboard/queue/pause", url.Values{"csrf": {csrf}}, true, "", 400)
	call("POST", "/dashboard/queue/pause", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, true, "", 303)
	if paused, _ := store.QueuePaused(ctx); !paused {
		t.Fatal("pause did not persist")
	}
	// The browser cookie cannot authorize the legacy bearer-only JSON API.
	call("GET", "/v1/jobs", nil, true, "", 401)
	badHost := httptest.NewRequest("GET", "http://evil.invalid/dashboard/", nil)
	badHost.AddCookie(session)
	badResponse := httptest.NewRecorder()
	h.ServeHTTP(badResponse, badHost)
	if badResponse.Code != 403 {
		t.Fatal("unexpected Host accepted")
	}
	repoPath := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoPath
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-b", "main")
	git("-c", "user.name=Forge Test", "-c", "user.email=forge@example.invalid", "commit", "--allow-empty", "-m", "fixture")
	sha := git("rev-parse", "HEAD")
	reg := queue.RegisterRequest{Source: repoPath, Ref: "refs/heads/main", Models: []string{"fixture/model"}}
	regJSON, _ := json.Marshal(reg)
	registered := call("POST", "/dashboard/repositories", url.Values{"csrf": {csrf}, "confirm": {"yes"}, "repository": {string(regJSON)}}, true, "", 303)
	location, err := url.Parse(registered.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	repoID := location.Query().Get("registered")
	if repoID == "" {
		t.Fatal("missing repository id")
	}
	request := queue.SubmitRequest{IdempotencyKey: "dashboard-complete", Plan: queue.Plan{RepositoryID: repoID, BaseSHA: sha, Approved: true, Simulation: true, VerifiedSimulation: true, Model: "fixture/model", Budget: queue.Budget{MaxAttempts: 1, MaxRequests: 4, MaxTokens: 100, MaxSeconds: 20}, Tasks: []queue.Task{{ID: "write-test", FakeDelayMS: 1000, Instructions: "Create fixture <script>alert(1)</script>", FakeWrite: &queue.FakeWrite{Path: "result.txt", Content: "verified\n"}, Verify: [][]string{{"sh", "-c", "test -f result.txt"}}}}}}
	submit := func(req queue.SubmitRequest) string {
		t.Helper()
		data, _ := json.Marshal(req)
		response := call("POST", "/dashboard/new", url.Values{"csrf": {csrf}, "confirm": {"yes"}, "plan": {string(data)}}, true, "", 303)
		return strings.TrimPrefix(response.Header().Get("Location"), "/dashboard/jobs/")
	}
	id := submit(request)
	if duplicate := submit(request); duplicate != id {
		t.Fatal("idempotency lost")
	}
	detail := call("GET", "/dashboard/jobs/"+id, nil, true, "", 200).Body.String()
	if strings.Contains(detail, "<script>alert(1)</script>") || !strings.Contains(detail, "&lt;script&gt;") || !strings.Contains(detail, "write-test") {
		t.Fatal("unescaped task or missing detail")
	}
	call("POST", "/dashboard/jobs/"+id+"/recover", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, true, "", 409)
	request.IdempotencyKey = "dashboard-blocked"
	request.Plan.Tasks[0].ID = "impossible-check"
	request.Plan.Tasks[0].FakeWrite = nil
	request.Plan.Tasks[0].FakeDelayMS = 0
	request.Plan.Tasks[0].Verify = [][]string{{"sh", "-c", "exit 1"}}
	blockedID := submit(request)
	request.IdempotencyKey = "dashboard-cancelled"
	cancelledID := submit(request)
	call("POST", "/dashboard/jobs/"+cancelledID+"/cancel", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, true, "", 303)
	request.IdempotencyKey = "dashboard-recovery"
	request.Priority = 100
	request.Plan.Tasks[0].ID = "recover-check"
	request.Plan.Tasks[0].Verify = [][]string{{"sh", "-c", "exit 0"}}
	recoveryID := submit(request)
	call("POST", "/dashboard/queue/resume", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, true, "", 303)
	oldWorker, err := store.RegisterWorker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.Claim(ctx, oldWorker, 1, time.Nanosecond)
	if err != nil || lease.Job.ID != recoveryID {
		t.Fatalf("expected recovery fixture claim: %v", err)
	}
	if err := store.Expire(ctx); err != nil {
		t.Fatal(err)
	}
	recoveryPage := call("GET", "/dashboard/jobs/"+recoveryID, nil, true, "", 200).Body.String()
	if !strings.Contains(recoveryPage, "Recover expired worker") {
		t.Fatal("recovery control missing")
	}
	call("POST", "/dashboard/jobs/"+recoveryID+"/recover", url.Values{"csrf": {csrf}}, true, "", 400)
	call("POST", "/dashboard/jobs/"+recoveryID+"/recover", url.Values{"csrf": {csrf}, "confirm": {"yes"}}, true, "", 303)
	scheduler := worker.Scheduler{Store: store, DataDir: data, Lanes: 1, Executor: worker.Fake{}}
	done := make(chan error, 1)
	go func() { done <- scheduler.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	wait := func(id, state string) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			job, err := store.Job(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if job.State == state {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("job %s never reached %s", id, state)
	}
	wait(recoveryID, "completed")
	wait(id, "running")
	active := call("GET", "/dashboard/?state=active&partial=1", nil, true, "", 200).Body.String()
	if !strings.Contains(active, "write-test") || !strings.Contains(active, "running") {
		t.Fatal("active task or state missing")
	}
	wait(id, "completed")
	wait(blockedID, "blocked")
	body := call("GET", "/dashboard/jobs/"+id+"?partial=1", nil, true, "", 200).Body.String()
	if !strings.Contains(body, "Complete verified proof") || !strings.Contains(body, "Verification evidence") || !strings.Contains(body, "exit 0") || strings.Contains(body, "<!doctype") {
		t.Fatal("missing verified partial content")
	}
	blocked := call("GET", "/dashboard/jobs/"+blockedID, nil, true, "", 200).Body.String()
	if !strings.Contains(blocked, "Partial proof") || !strings.Contains(blocked, "exit 1") || !strings.Contains(blocked, "blocked") {
		t.Fatal("blocked job evidence missing")
	}
	p := call("GET", "/dashboard/jobs/"+id+"/proof", nil, true, "", 200)
	if !strings.Contains(p.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("proof not downloaded")
	}
	var proof queue.ProofResponse
	if err := json.Unmarshal(p.Body.Bytes(), &proof); err != nil || !proof.Packet.Complete {
		t.Fatalf("proof invalid: %v", err)
	}
	digest := proof.Packet.Evidence[0].DiffHash
	artifact := call("GET", "/dashboard/jobs/"+id+"/artifacts/"+digest, nil, true, "", 200)
	if !strings.Contains(artifact.Body.String(), "+verified") {
		t.Fatal("diff missing")
	}
	call("GET", "/dashboard/jobs/"+blockedID+"/artifacts/"+digest, nil, true, "", 404)
	filtered := call("GET", "/dashboard/?state=completed", nil, true, "", 200).Body.String()
	if !strings.Contains(filtered, "write-test") && !strings.Contains(filtered, "All tasks processed") {
		t.Fatal("completed filter missing")
	}
	if strings.Contains(filtered, "impossible-check") {
		t.Fatal("blocked job leaked into completed filter")
	}
	call("POST", "/dashboard/logout", url.Values{"csrf": {csrf}}, true, "", 303)
}
