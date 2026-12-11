//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
)

const testGitHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"

func TestAppDeployKey(t *testing.T) {
	agent := &fakeDeployAgent{hostKey: testGitHostKey}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, "UPDATE hosting_accounts SET runtime_state = 'running' WHERE id = $1", acc.ID); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	b.login(email)
	body := appBodyFor("shop-api")
	body["git_url"] = "git@github.com:acme/private-api.git"
	id := b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/apps", body)["id"].(string)
	appRef := map[string]any{"app_id": id}

	// An SSH URL needs the deploy key first.
	if _, r := b.do("POST", "/api/v1/apps/"+id+"/deploy", map[string]any{}); r["detail"] != "deploy_key_required" {
		t.Fatalf("deploy without key: %v", r)
	}
	ga := b.must(200, "GET", "/api/v1/apps/"+id+"/git-access", nil)
	if ga["ssh"] != true || ga["deploy_key"] != nil || ga["host_key"] != nil || ga["webhook"] != nil {
		t.Fatalf("git access = %v", ga)
	}
	dk := b.must(201, "POST", "/api/v1/apps/"+id+"/deploy-key", nil)["deploy_key"].(map[string]any)
	pub := dk["public_key"].(string)
	if !strings.HasPrefix(pub, "ssh-ed25519 ") || !strings.HasSuffix(pub, " orbiopanel-shop-api") || !strings.HasPrefix(dk["fingerprint"].(string), "SHA256:") {
		t.Fatalf("deploy key = %v", dk)
	}
	// Stored sealed; the audit log has the fingerprint only.
	var sealed []byte
	var meta string
	if err := e.pool.QueryRow(ctx, "SELECT deploy_key_sealed FROM apps WHERE id = $1", id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, "SELECT metadata::text FROM audit_log WHERE action = 'app.deploy_key.create' AND target_id = $1", id).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("OPENSSH")) || !strings.Contains(meta, dk["fingerprint"].(string)) || strings.Contains(meta, "PRIVATE") {
		t.Fatalf("sealed %q, audit %s", sealed[:min(20, len(sealed))], meta)
	}

	// Someone else sees nothing and changes nothing.
	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "GET", "/api/v1/apps/"+id+"/git-access", nil)
	ob.must(404, "POST", "/api/v1/apps/"+id+"/deploy-key", nil)
	ob.must(404, "POST", "/api/v1/apps/"+id+"/webhook", nil)

	// The first deploy gets the key, no pinned host key, and pins the one seen.
	out := b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	e.runAppJob(agent, jobs.TypeAppDeploy, out["job"].(map[string]any), acc.ID, appRef)
	br := agent.builds[0]
	signer, err := ssh.ParsePrivateKey(br.GetDeployKey())
	if err != nil || strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))+" orbiopanel-shop-api" != pub || br.GetGitHostKey() != "" {
		t.Fatalf("build key %v, host key %q", err, br.GetGitHostKey())
	}
	hk, _ := b.must(200, "GET", "/api/v1/apps/"+id+"/git-access", nil)["host_key"].(map[string]any)
	if hk == nil || hk["key"] != testGitHostKey || !strings.HasPrefix(hk["fingerprint"].(string), "SHA256:") {
		t.Fatalf("host key = %v", hk)
	}
	if log := e.jobLog(out["job"].(map[string]any)["id"].(string)); !strings.Contains(log, "Pinned the Git server's host key SHA256:") || strings.Contains(log, "OPENSSH") {
		t.Fatalf("job log:\n%s", log)
	}

	// Later deploys must see the same key.
	out = b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	e.runAppJob(agent, jobs.TypeAppDeploy, out["job"].(map[string]any), acc.ID, appRef)
	if agent.builds[1].GetGitHostKey() != testGitHostKey {
		t.Fatalf("second build host key %q", agent.builds[1].GetGitHostKey())
	}

	// A new URL forgets the pinned key; so does the reset.
	upd := appBodyFor("x")
	delete(upd, "name")
	delete(upd, "runtime")
	upd["git_url"] = "ssh://git@git.example.com:2222/acme/private-api.git"
	b.must(200, "PUT", "/api/v1/apps/"+id, upd)
	if ga := b.must(200, "GET", "/api/v1/apps/"+id+"/git-access", nil); ga["host_key"] != nil || ga["deploy_key"] == nil {
		t.Fatalf("after URL change = %v", ga)
	}
	if _, err := e.pool.Exec(ctx, "UPDATE apps SET git_host_key = $2 WHERE id = $1", id, testGitHostKey); err != nil {
		t.Fatal(err)
	}
	if ga := b.must(200, "DELETE", "/api/v1/apps/"+id+"/git-host-key", nil); ga["host_key"] != nil {
		t.Fatalf("after reset = %v", ga)
	}
	// Without the key, SSH deploys stop again; an https app never sends one.
	b.must(200, "DELETE", "/api/v1/apps/"+id+"/deploy-key", nil)
	if _, r := b.do("POST", "/api/v1/apps/"+id+"/deploy", map[string]any{}); r["detail"] != "deploy_key_required" {
		t.Fatalf("deploy after key removal: %v", r)
	}
	upd["git_url"] = "https://github.com/acme/shop-api.git"
	b.must(200, "PUT", "/api/v1/apps/"+id, upd)
	b.must(201, "POST", "/api/v1/apps/"+id+"/deploy-key", nil)
	out = b.must(202, "POST", "/api/v1/apps/"+id+"/deploy", map[string]any{})
	e.runAppJob(agent, jobs.TypeAppDeploy, out["job"].(map[string]any), acc.ID, appRef)
	if last := agent.builds[len(agent.builds)-1]; len(last.GetDeployKey()) != 0 || last.GetGitHostKey() != "" {
		t.Fatalf("https build got a key: %v", last)
	}
}

// hook delivers a webhook as a Git host would: no session, no CSRF token.
func (e *env) hook(path string, headers map[string]string, body []byte) (int, map[string]any) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	n := ipCounter.Add(1)
	req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.%d.%d", (n>>8)&255, n&255))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := e.srv.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func githubSig(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func TestAppWebhook(t *testing.T) {
	agent := &fakeDeployAgent{}
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, "UPDATE hosting_accounts SET runtime_state = 'running' WHERE id = $1", acc.ID); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	b.login(email)
	id := b.must(201, "POST", "/api/v1/accounts/"+acc.ID.String()+"/apps", appBodyFor("shop-api"))["id"].(string)
	appRef := map[string]any{"app_id": id}
	path := "/api/v1/hooks/apps/" + id
	sha := strings.Repeat("cd", 20)
	push := []byte(`{"ref":"refs/heads/main","after":"` + sha + `","deleted":false}`)

	// Off: unknown to the outside, like an app that does not exist.
	if c, _ := e.hook(path, map[string]string{"X-Hub-Signature-256": githubSig("x", push), "X-GitHub-Event": "push"}, push); c != 404 {
		t.Fatalf("webhook off: %d", c)
	}
	on := b.must(201, "POST", "/api/v1/apps/"+id+"/webhook", nil)
	secret := on["secret"].(string)
	wh := on["webhook"].(map[string]any)
	if len(secret) != 43 || !strings.HasSuffix(wh["url"].(string), path) {
		t.Fatalf("webhook = %v", on)
	}
	if ga := b.must(200, "GET", "/api/v1/apps/"+id+"/git-access", nil); ga["secret"] != nil || ga["webhook"] == nil {
		t.Fatalf("git access shows %v", ga)
	}
	gh := func(event string, body []byte) (int, map[string]any) {
		return e.hook(path, map[string]string{"X-Hub-Signature-256": githubSig(secret, body), "X-GitHub-Event": event, "X-GitHub-Delivery": "d-1"}, body)
	}

	for _, h := range []map[string]string{
		{"X-GitHub-Event": "push"}, // unsigned
		{"X-Hub-Signature-256": githubSig("wrong", push), "X-GitHub-Event": "push"},
		{"X-Hub-Signature-256": "sha256=" + strings.Repeat("0", 64), "X-GitHub-Event": "push"},
		{"X-Gitlab-Token": "wrong", "X-Gitlab-Event": "Push Hook"},
	} {
		if c, r := e.hook(path, h, push); c != 401 || r["detail"] != "bad_signature" {
			t.Errorf("%v: %d %v", h, c, r)
		}
	}
	if c, r := gh("ping", []byte(`{"zen":"hi"}`)); c != 200 || r["result"] != "pong" {
		t.Fatalf("ping: %d %v", c, r)
	}
	if c, r := gh("issues", push); c != 200 || r["reason"] != "not_a_push" {
		t.Fatalf("issues: %d %v", c, r)
	}
	other := []byte(`{"ref":"refs/heads/dev","after":"` + sha + `"}`)
	if c, r := gh("push", other); c != 200 || r["reason"] != "other_branch" {
		t.Fatalf("other branch: %d %v", c, r)
	}
	gone := []byte(`{"ref":"refs/heads/main","after":"` + strings.Repeat("0", 40) + `","deleted":true}`)
	if c, r := gh("push", gone); c != 200 || r["reason"] != "branch_deleted" {
		t.Fatalf("deleted: %d %v", c, r)
	}
	bad := []byte(`{"ref":"refs/heads/main","after":"HEAD"}`)
	if c, _ := gh("push", bad); c != 400 {
		t.Fatalf("bad commit: %d", c)
	}

	// A signed push to the branch deploys that commit; a second waits.
	c, r := gh("push", push)
	if c != 202 || r["result"] != "deploying" || r["commit"] != sha {
		t.Fatalf("push: %d %v", c, r)
	}
	if c, r := gh("push", push); c != 409 || r["detail"] != "app_busy" {
		t.Fatalf("second push: %d %v", c, r)
	}
	var jobOwner string
	if err := e.pool.QueryRow(ctx, "SELECT owner_id::text FROM jobs WHERE id = $1", r["job_id"]).Scan(&jobOwner); err != nil || jobOwner != owner.ID.String() {
		t.Fatalf("job owner %q, %v", jobOwner, err)
	}
	e.runAppJob(agent, jobs.TypeAppDeploy, map[string]any{"id": r["job_id"]}, acc.ID, map[string]any{"app_id": id, "commit": sha})
	if got := agent.builds[0].GetCommit(); got != sha {
		t.Fatalf("built %q", got)
	}
	var meta string
	var actor *string
	if err := e.pool.QueryRow(ctx, "SELECT metadata::text, actor_user_id::text FROM audit_log WHERE action = 'app.deploy' AND target_id = $1 AND result = 'success'", id).Scan(&meta, &actor); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(meta, `"trigger": "webhook"`) || !strings.Contains(meta, `"provider": "github"`) || actor != nil {
		t.Fatalf("audit %s actor %v", meta, actor)
	}

	// GitLab: the token, and checkout_sha; GitHub's form encoding also works.
	gl := []byte(`{"ref":"refs/heads/main","after":"` + strings.Repeat("ef", 20) + `","checkout_sha":"` + strings.Repeat("ef", 20) + `"}`)
	c, r = e.hook(path, map[string]string{"X-Gitlab-Token": secret, "X-Gitlab-Event": "Push Hook"}, gl)
	if c != 202 || r["commit"] != strings.Repeat("ef", 20) {
		t.Fatalf("gitlab: %d %v", c, r)
	}
	e.runAppJob(agent, jobs.TypeAppDeploy, map[string]any{"id": r["job_id"]}, acc.ID, appRef)
	form := []byte("payload=" + url.QueryEscape(string(push)))
	c, r = e.hook(path, map[string]string{"X-Hub-Signature-256": githubSig(secret, form), "X-GitHub-Event": "push", "Content-Type": "application/x-www-form-urlencoded"}, form)
	if c != 202 {
		t.Fatalf("form: %d %v", c, r)
	}
	e.runAppJob(agent, jobs.TypeAppDeploy, map[string]any{"id": r["job_id"]}, acc.ID, appRef)

	// A refused deploy is audited too.
	if _, err := e.pool.Exec(ctx, "UPDATE hosting_accounts SET status = 'suspended' WHERE id = $1", acc.ID); err != nil {
		t.Fatal(err)
	}
	if c, _ := gh("push", push); c != 409 {
		t.Fatalf("suspended account: %d", c)
	}
	if err := e.pool.QueryRow(ctx, "SELECT metadata->>'trigger' FROM audit_log WHERE action = 'app.deploy' AND target_id = $1 AND result = 'error' AND metadata->>'reason' = 'account_suspended'", id).Scan(&meta); err != nil || meta != "webhook" {
		t.Fatalf("refused deploy not audited: %q %v", meta, err)
	}
	if _, err := e.pool.Exec(ctx, "UPDATE hosting_accounts SET status = 'active' WHERE id = $1", acc.ID); err != nil {
		t.Fatal(err)
	}

	// Too large, a new secret, then off.
	if c, _ := e.hook(path, map[string]string{"X-Gitlab-Token": secret}, bytes.Repeat([]byte("a"), 2<<20)); c != 413 {
		t.Fatalf("large body: %d", c)
	}
	newSecret := b.must(201, "POST", "/api/v1/apps/"+id+"/webhook", nil)["secret"].(string)
	if c, _ := gh("push", push); c != 401 || newSecret == secret {
		t.Fatalf("old secret after rotation: %d", c)
	}
	b.must(200, "DELETE", "/api/v1/apps/"+id+"/webhook", nil)
	if c, _ := e.hook(path, map[string]string{"X-Gitlab-Token": newSecret, "X-Gitlab-Event": "Push Hook"}, gl); c != 404 {
		t.Fatalf("after turning off: %d", c)
	}
	if c, _ := e.hook("/api/v1/hooks/apps/not-a-uuid", nil, push); c != 404 {
		t.Fatalf("bad id: %d", c)
	}
}
