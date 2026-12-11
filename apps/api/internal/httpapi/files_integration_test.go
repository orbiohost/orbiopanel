//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

// fakeFiles is an in-memory agent file manager: enough to test the API's
// mapping, checks and upload flow (the agent's own tests cover the files).
type fakeFiles struct {
	agentv1.UnimplementedAgentServiceServer
	mu      sync.Mutex
	files   map[string][]byte
	mtimes  map[string]int64
	dirs    map[string]bool
	uploads map[string][]byte
	clock   int64
	// accounts records which account each call named.
	accounts []string
}

func newFakeFiles() *fakeFiles {
	return &fakeFiles{files: map[string][]byte{}, mtimes: map[string]int64{}, dirs: map[string]bool{"": true}, uploads: map[string][]byte{}, clock: 1_700_000_000_123_456_789}
}

func fileErr(code codes.Code, msg string) error { return status.Error(code, msg) }

func (f *fakeFiles) note(a *agentv1.AccountRef) {
	f.accounts = append(f.accounts, a.GetName())
}

func (f *fakeFiles) entry(p string) *agentv1.FileEntry {
	if f.dirs[p] {
		return &agentv1.FileEntry{Name: p, Kind: agentv1.FileKind_FILE_KIND_DIR, Mode: 0o755}
	}
	return &agentv1.FileEntry{Name: p, Kind: agentv1.FileKind_FILE_KIND_FILE, Mode: 0o644, Size: uint64(len(f.files[p])), MtimeUnixNano: f.mtimes[p]}
}

func parentOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

func (f *fakeFiles) put(p string, b []byte) {
	f.clock += 1000
	f.files[p], f.mtimes[p] = b, f.clock
}

func (f *fakeFiles) ListDir(_ context.Context, r *agentv1.ListDirRequest) (*agentv1.ListDirResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.note(r.GetAccount())
	if !f.dirs[r.GetPath()] {
		return nil, fileErr(codes.NotFound, "path_not_found")
	}
	out := &agentv1.ListDirResponse{}
	for d := range f.dirs {
		if d != "" && parentOf(d) == r.GetPath() {
			e := f.entry(d)
			e.Name = d[strings.LastIndexByte(d, '/')+1:]
			out.Entries = append(out.Entries, e)
		}
	}
	for p := range f.files {
		if parentOf(p) == r.GetPath() {
			e := f.entry(p)
			e.Name = p[strings.LastIndexByte(p, '/')+1:]
			out.Entries = append(out.Entries, e)
		}
	}
	return out, nil
}

func (f *fakeFiles) ReadFile(r *agentv1.ReadFileRequest, st grpc.ServerStreamingServer[agentv1.ReadFileResponse]) error {
	f.mu.Lock()
	b, ok := f.files[r.GetPath()]
	e := f.entry(r.GetPath())
	f.note(r.GetAccount())
	f.mu.Unlock()
	if !ok {
		return fileErr(codes.NotFound, "path_not_found")
	}
	if m := r.GetMaxBytes(); m > 0 && uint64(len(b)) > m {
		return fileErr(codes.FailedPrecondition, "file_too_large")
	}
	if err := st.Send(&agentv1.ReadFileResponse{Info: e}); err != nil {
		return err
	}
	for len(b) > 0 { // several messages, as the agent sends
		n := min(len(b), 3)
		if err := st.Send(&agentv1.ReadFileResponse{Data: b[:n]}); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (f *fakeFiles) WriteFile(_ context.Context, r *agentv1.WriteFileRequest) (*agentv1.WriteFileResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.note(r.GetAccount())
	_, exists := f.files[r.GetPath()]
	switch {
	case !f.dirs[parentOf(r.GetPath())]:
		return nil, fileErr(codes.NotFound, "path_not_found")
	case exists && r.GetCreate():
		return nil, fileErr(codes.AlreadyExists, "path_exists")
	case exists && r.GetExpectedMtimeUnixNano() != 0 && r.GetExpectedMtimeUnixNano() != f.mtimes[r.GetPath()]:
		return nil, fileErr(codes.Aborted, "file_changed")
	}
	f.put(r.GetPath(), r.GetContent())
	return &agentv1.WriteFileResponse{Info: f.entry(r.GetPath())}, nil
}

func (f *fakeFiles) MakeDir(_ context.Context, r *agentv1.MakeDirRequest) (*agentv1.MakeDirResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.note(r.GetAccount())
	if f.dirs[r.GetPath()] {
		return nil, fileErr(codes.AlreadyExists, "path_exists")
	}
	f.dirs[r.GetPath()] = true
	return &agentv1.MakeDirResponse{}, nil
}

func (f *fakeFiles) UploadChunk(_ context.Context, r *agentv1.UploadChunkRequest) (*agentv1.UploadChunkResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.note(r.GetAccount())
	b, ok := f.uploads[r.GetUploadId()]
	if !ok && r.GetOffset() != 0 {
		return nil, fileErr(codes.NotFound, "upload_not_found")
	}
	if len(r.GetData()) == 0 {
		f.uploads[r.GetUploadId()] = b
		return &agentv1.UploadChunkResponse{Received: uint64(len(b))}, nil
	}
	if uint64(len(b)) != r.GetOffset() {
		return nil, fileErr(codes.FailedPrecondition, "upload_offset_mismatch")
	}
	if uint64(len(b)+len(r.GetData())) > r.GetMaxTotal() {
		return nil, fileErr(codes.FailedPrecondition, "upload_too_large")
	}
	f.uploads[r.GetUploadId()] = append(b, r.GetData()...)
	return &agentv1.UploadChunkResponse{Received: uint64(len(f.uploads[r.GetUploadId()]))}, nil
}

func (f *fakeFiles) FinishUpload(_ context.Context, r *agentv1.FinishUploadRequest) (*agentv1.FinishUploadResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.note(r.GetAccount())
	b, ok := f.uploads[r.GetUploadId()]
	switch {
	case !ok:
		return nil, fileErr(codes.NotFound, "upload_not_found")
	case uint64(len(b)) != r.GetSize():
		return nil, fileErr(codes.FailedPrecondition, "upload_incomplete")
	}
	if _, exists := f.files[r.GetPath()]; exists && !r.GetOverwrite() {
		return nil, fileErr(codes.AlreadyExists, "path_exists")
	}
	delete(f.uploads, r.GetUploadId())
	f.put(r.GetPath(), b)
	return &agentv1.FinishUploadResponse{Info: f.entry(r.GetPath())}, nil
}

// raw sends a non-JSON request the way the web app does.
func (b *browser) raw(method, path string, body []byte) (int, http.Header, []byte) {
	b.e.t.Helper()
	if method != http.MethodGet && b.csrf == "" {
		_, r := b.do(http.MethodGet, "/api/v1/auth/csrf", nil)
		b.csrf, _ = r["csrf_token"].(string)
	}
	req, _ := http.NewRequest(method, b.e.srv.URL+path, bytes.NewReader(body))
	req.Header.Set("X-Forwarded-For", b.ip)
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Origin", b.e.origin)
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, out
}

func (e *env) auditCount(action, target string) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), "SELECT count(*) FROM audit_log WHERE action = $1 AND target_id = $2", action, target).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestFilesEditAndDownload(t *testing.T) {
	agent := newFakeFiles()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/files"

	b.must(204, "POST", base+"/folders", map[string]any{"path": "public_html"})
	b.must(409, "POST", base+"/folders", map[string]any{"path": "public_html"})
	saved := b.must(200, "PUT", base+"/content", map[string]any{"path": "public_html/index.php", "content": "<?php echo 1;", "create": true})
	entry := saved["entry"].(map[string]any)
	version := entry["version"].(string)
	if entry["kind"] != "file" || entry["size"].(float64) != 13 || version == "" {
		t.Fatalf("entry = %v", entry)
	}
	b.must(409, "PUT", base+"/content", map[string]any{"path": "public_html/index.php", "content": "x", "create": true})

	got := b.must(200, "GET", base+"/content?path="+url.QueryEscape("public_html/index.php"), nil)
	if got["content"] != "<?php echo 1;" || got["entry"].(map[string]any)["version"] != version {
		t.Fatalf("content = %v", got)
	}
	// Saving from the version read works once; the second save is stale.
	b.must(200, "PUT", base+"/content", map[string]any{"path": "public_html/index.php", "content": "<?php echo 2;", "version": version})
	_, stale := b.do("PUT", base+"/content", map[string]any{"path": "public_html/index.php", "content": "<?php echo 3;", "version": version})
	if stale["detail"] != "file_changed" {
		t.Fatalf("stale save = %v", stale)
	}

	list := b.must(200, "GET", base+"?path=public_html", nil)
	if es := list["entries"].([]any); len(es) != 1 || es[0].(map[string]any)["name"] != "index.php" {
		t.Fatalf("list = %v", list)
	}
	_, missing := b.do("GET", base+"?path=nope", nil)
	if missing["detail"] != "path_not_found" {
		t.Fatalf("missing = %v", missing)
	}
	code, bad := b.do("GET", base+"?path="+url.QueryEscape("a\x00b"), nil)
	if code != 422 || bad["detail"] != "invalid_path" {
		t.Fatalf("NUL path: %d %v", code, bad)
	}

	agent.mu.Lock()
	agent.put("public_html/logo.bin", []byte{0xff, 0x00, 0x10})
	agent.mu.Unlock()
	_, notText := b.do("GET", base+"/content?path="+url.QueryEscape("public_html/logo.bin"), nil)
	if notText["detail"] != "file_not_text" {
		t.Fatalf("binary = %v", notText)
	}

	dl, hdr, body := b.raw("GET", base+"/download?path="+url.QueryEscape("public_html/index.php"), nil)
	if dl != 200 || string(body) != "<?php echo 2;" {
		t.Fatalf("download: %d %q", dl, body)
	}
	if hdr.Get("Content-Disposition") != `attachment; filename=index.php` ||
		hdr.Get("Content-Type") != "application/octet-stream" ||
		hdr.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(hdr.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("download headers: %v", hdr)
	}

	if e.auditCount("files.write", acc.ID.String()) != 4 || e.auditCount("files.mkdir", acc.ID.String()) != 2 {
		t.Fatal("changes not audited")
	}
	// The owner's own reads are not audited; an admin's are.
	if e.auditCount("files.download", acc.ID.String()) != 0 {
		t.Fatal("owner's download audited")
	}
	_, adminEmail := e.createUser(authz.RoleAdmin)
	admin := e.browser()
	admin.login(adminEmail)
	admin.must(200, "GET", base+"?path=public_html", nil)
	if e.auditCount("files.list", acc.ID.String()) != 1 {
		t.Fatal("admin's read not audited")
	}
	for _, name := range agent.accounts {
		if name != acc.Name {
			t.Fatalf("agent called for account %q", name)
		}
	}
}

func TestFilesUpload(t *testing.T) {
	agent := newFakeFiles()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	b := e.browser()
	b.login(email)
	base := "/api/v1/accounts/" + acc.ID.String() + "/files"

	up := b.must(200, "POST", base+"/uploads", map[string]any{"path": "big.txt", "size": 10})
	id := up["upload_id"].(string)
	if up["chunk_size"].(float64) != 4<<20 {
		t.Fatalf("upload = %v", up)
	}
	chunk := func(off int, data string) (int, string) {
		c, _, body := b.raw("PUT", base+"/uploads/"+id+"?offset="+strconv.Itoa(off), []byte(data))
		return c, string(body)
	}
	if c, body := chunk(0, "hello"); c != 200 || !strings.Contains(body, `"received":5`) {
		t.Fatalf("chunk 1: %d %s", c, body)
	}
	if c, body := chunk(3, "xx"); c != 409 || !strings.Contains(body, "upload_offset_mismatch") {
		t.Fatalf("bad offset: %d %s", c, body)
	}
	st := b.must(200, "GET", base+"/uploads/"+id, nil)
	if st["received"].(float64) != 5 || st["size"].(float64) != 10 {
		t.Fatalf("status = %v", st)
	}
	_, early := b.do("POST", base+"/uploads/"+id+"/complete", nil)
	if early["detail"] != "upload_incomplete" {
		t.Fatalf("early complete = %v", early)
	}
	if c, body := chunk(5, "world!"); c != 413 || !strings.Contains(body, "upload_too_large") {
		t.Fatalf("past the declared size: %d %s", c, body)
	}
	if c, _ := chunk(5, "world"); c != 200 {
		t.Fatalf("chunk 2: %d", c)
	}

	// Another user cannot see or use the session, even with the id.
	other, otherEmail := e.createUser(authz.RoleUser)
	otherAcc := e.createAccount(other.ID)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "GET", base+"/uploads/"+id, nil)
	ob.must(404, "GET", "/api/v1/accounts/"+otherAcc.ID.String()+"/files/uploads/"+id, nil)

	done := b.must(200, "POST", base+"/uploads/"+id+"/complete", nil)
	if done["entry"].(map[string]any)["size"].(float64) != 10 || string(agent.files["big.txt"]) != "helloworld" {
		t.Fatalf("complete = %v", done)
	}
	b.must(404, "POST", base+"/uploads/"+id+"/complete", nil)
	// The early, refused completion is recorded too.
	if e.auditCount("files.upload", acc.ID.String()) != 2 {
		t.Fatal("upload not audited")
	}

	// Chunks need the CSRF token like every other change.
	req, _ := http.NewRequest("PUT", e.srv.URL+base+"/uploads/"+id+"?offset=0", strings.NewReader("x"))
	req.Header.Set("Origin", e.origin)
	res, err := b.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("chunk without CSRF: %d", res.StatusCode)
	}
}

func TestFilesAccessRules(t *testing.T) {
	agent := newFakeFiles()
	e := newEnvWith(t, agent)
	owner, email := e.createUser(authz.RoleUser)
	acc := e.createAccount(owner.ID)
	base := "/api/v1/accounts/" + acc.ID.String() + "/files"

	_, otherEmail := e.createUser(authz.RoleUser)
	ob := e.browser()
	ob.login(otherEmail)
	ob.must(404, "GET", base, nil)
	ob.must(404, "POST", base+"/folders", map[string]any{"path": "x"})
	if c, _, _ := ob.raw("GET", base+"/download?path=a", nil); c != 404 {
		t.Fatalf("other user's download: %d", c)
	}
	anon := e.browser()
	anon.must(401, "GET", base, nil)
	if c, _, _ := anon.raw("GET", base+"/download?path=a", nil); c != 401 {
		t.Fatalf("anonymous download: %d", c)
	}

	b := e.browser()
	b.login(email)
	ctx := context.Background()
	if _, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: acc.ID, Status: "suspended", DesiredStatus: "suspended"}); err != nil {
		t.Fatal(err)
	}
	b.must(200, "GET", base, nil)
	_, sus := b.do("POST", base+"/folders", map[string]any{"path": "x"})
	if sus["detail"] != "account_suspended" {
		t.Fatalf("suspended write = %v", sus)
	}
	if c, _, body := b.raw("PUT", base+"/uploads/"+acc.ID.String()+"?offset=0", []byte("x")); c != 409 || !strings.Contains(string(body), "account_suspended") {
		t.Fatalf("suspended chunk: %d %s", c, body)
	}
	if _, err := e.q.SetHostingAccountState(ctx, sqlc.SetHostingAccountStateParams{ID: acc.ID, Status: "error", DesiredStatus: "deleted"}); err != nil {
		t.Fatal(err)
	}
	_, del := b.do("GET", base, nil)
	if del["detail"] != "account_deleting" {
		t.Fatalf("deleting read = %v", del)
	}
	if len(agent.accounts) != 1 {
		t.Fatalf("agent called %d times, want 1 (the suspended read)", len(agent.accounts))
	}
}
