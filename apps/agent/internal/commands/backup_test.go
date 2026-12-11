package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

const testRepoPW = "0123456789abcdef-secret"

func newBackupService(t *testing.T) (*Service, *fakeDocker) {
	t.Helper()
	s, d := newAppsService(t)
	s.Backups = BackupConfig{Image: "restic/restic:test", Root: filepath.Join(t.TempDir(), "backups")}
	old := chownRepo
	chownRepo = func(string, int, int) error { return nil }
	t.Cleanup(func() { chownRepo = old })
	return s, d
}

// resticArgs returns the restic arguments of each exec (after --json).
func resticArgs(d *fakeDocker) [][]string {
	var out [][]string
	for _, e := range d.execs {
		if len(e.Cmd) > 2 && e.Cmd[0] == "/usr/bin/restic" && e.Cmd[1] == "--json" {
			out = append(out, e.Cmd[2:])
		}
	}
	return out
}

func TestBackupAccount(t *testing.T) {
	s, d := newBackupService(t)
	d.execFn = func(_ string, spec execSpec) (execResult, error) {
		if spec.Cmd[2] == "backup" {
			return execResult{Stdout: []byte(`{"message_type":"status","percent_done":0.5}
{"message_type":"summary","snapshot_id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","total_files_processed":12,"total_bytes_processed":3456,"data_added_packed":789}
`)}, nil
		}
		return execResult{}, nil
	}
	res, err := s.BackupAccount(context.Background(), &agentv1.BackupAccountRequest{Meta: meta(), Account: ref("shop", 20010), Password: testRepoPW})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetSnapshotId()[:8] != "01234567" || res.GetFiles() != 12 || res.GetTotalBytes() != 3456 || res.GetAddedBytes() != 789 {
		t.Fatalf("res = %v", res)
	}
	args := resticArgs(d)
	if len(args) != 2 || args[0][0] != "init" || args[1][0] != "backup" {
		t.Fatalf("restic calls = %v", args)
	}
	b := args[1]
	if b[len(b)-2] != "--" || b[len(b)-1] != "/data" || !slices.Contains(b, "/data/.cache") || !slices.Contains(b, "/data/trash") {
		t.Errorf("backup args = %v", b)
	}
	spec := d.containers["orbio-backup-shop"]
	if spec != nil {
		t.Error("the backup container was left behind")
	}
	// The container: the account's user, no network, only home and repo.
	var created ctrSpec
	for _, e := range d.execs {
		if !slices.Contains(e.Env, "RESTIC_PASSWORD="+testRepoPW) || !slices.Contains(e.Env, "RESTIC_REPOSITORY=/repo") || e.User != "20010:20011" {
			t.Errorf("exec env/user = %v %s", e.Env, e.User)
		}
		for _, a := range e.Cmd {
			if strings.Contains(a, testRepoPW) {
				t.Error("password on the command line")
			}
		}
	}
	for _, c := range d.calls {
		if strings.HasPrefix(c, "create orbio-backup-shop") {
			created = ctrSpec{Name: "x"}
		}
	}
	if created.Name == "" {
		t.Errorf("no backup container created: %v", d.calls)
	}
	if fi, err := os.Stat(filepath.Join(s.Backups.Root, "shop")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("repo dir: %v %v", fi, err)
	}

	// The repository exists now (config file): no second init.
	if err := os.WriteFile(filepath.Join(s.Backups.Root, "shop", "config"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.execs = nil
	if _, err := s.BackupAccount(context.Background(), &agentv1.BackupAccountRequest{Meta: meta(), Account: ref("shop", 20010), Password: testRepoPW}); err != nil {
		t.Fatal(err)
	}
	if args := resticArgs(d); len(args) != 1 || args[0][0] != "backup" {
		t.Fatalf("second backup calls = %v", args)
	}
}

func TestBackupRefuses(t *testing.T) {
	s, d := newBackupService(t)
	d.execFn = func(string, execSpec) (execResult, error) { return execResult{ExitCode: 1}, nil }
	ctx := context.Background()
	acct := ref("shop", 20010)
	for _, pw := range []string{"short", strings.Repeat("a", 129), "has space in it 123456"} {
		if _, err := s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: acct, Password: pw}); !errors.Is(err, errInvalidBackup) {
			t.Errorf("password %q: %v", pw, err)
		}
	}
	for _, c := range []struct{ id, path string }{{"xyz", "."}, {"0123456789abcdef", "../etc"}, {"0123456789abcdef", "/abs"}, {"ABCDEF0123", "."}} {
		if _, err := s.ListBackupFiles(ctx, &agentv1.ListBackupFilesRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: c.id, Path: c.path}); !errors.Is(err, errInvalidBackup) {
			t.Errorf("list %v: %v", c, err)
		}
		if _, err := s.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: c.id, Path: c.path}); !errors.Is(err, errInvalidBackup) {
			t.Errorf("restore %v: %v", c, err)
		}
	}
	// A failing backup is an error, not an empty snapshot.
	if _, err := s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: acct, Password: testRepoPW}); !errors.Is(err, errBackupFailed) {
		t.Errorf("failed backup: %v", err)
	}
	if _, err := s.ForgetBackups(ctx, &agentv1.ForgetBackupsRequest{Meta: meta(), Account: acct, Password: testRepoPW}); !errors.Is(err, errInvalidBackup) {
		t.Errorf("forget keeping nothing: %v", err)
	}
	s.Backups.Image = ""
	if _, err := s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: acct, Password: testRepoPW}); !errors.Is(err, errBackupsOff) {
		t.Errorf("backups off: %v", err)
	}
}

func TestListAndRestoreBackup(t *testing.T) {
	s, d := newBackupService(t)
	const snap = "89abcdef01234567"
	d.execFn = func(_ string, spec execSpec) (execResult, error) {
		switch spec.Cmd[2] {
		case "ls":
			return execResult{Stdout: []byte(`{"time":"2026-12-10T10:00:00Z","id":"x","struct_type":"snapshot"}
{"name":"public_html","type":"dir","path":"/data/public_html","size":0,"mode":2147484141,"mtime":"2026-12-10T09:00:00Z","struct_type":"node"}
{"name":"index.php","type":"file","path":"/data/public_html/index.php","size":42,"mode":420,"mtime":"2026-12-10T09:00:00Z","struct_type":"node"}
{"name":"नमस्ते.txt","type":"file","path":"/data/नमस्ते.txt","size":3,"mode":420,"mtime":"2026-12-10T09:00:00Z","struct_type":"node"}
{"name":"bad\u0007name","type":"file","path":"/data/bad\u0007name","size":1,"mode":420,"mtime":"2026-12-10T09:00:00Z","struct_type":"node"}
`)}, nil
		case "restore":
			return execResult{Stdout: []byte(`{"message_type":"summary","files_restored":7}` + "\n")}, nil
		}
		return execResult{}, nil
	}
	ctx := context.Background()
	acct := ref("shop", 20010)
	ls, err := s.ListBackupFiles(ctx, &agentv1.ListBackupFilesRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: snap, Path: "."})
	if err != nil {
		t.Fatal(err)
	}
	if len(ls.GetEntries()) != 2 || ls.GetEntries()[0].GetName() != "public_html" || ls.GetEntries()[0].GetKind() != agentv1.FileKind_FILE_KIND_DIR || ls.GetEntries()[1].GetName() != "नमस्ते.txt" {
		t.Fatalf("entries = %v", ls.GetEntries())
	}

	r, err := s.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: snap, Path: "public_html/index.php"})
	if err != nil || r.GetRestoredTo() != "restored-89abcdef" || r.GetFiles() != 7 {
		t.Fatalf("restore = %v %v", r, err)
	}
	args := resticArgs(d)
	last := args[len(args)-1]
	want := []string{"restore", "--target", "/data/restored-89abcdef", "--include", "/public_html/index.php", "--", snap + ":/data"}
	if !slices.Equal(last, want) {
		t.Fatalf("restore args = %v", last)
	}
	// The target is never reused.
	home := s.host.(*fakeHost).homeDir
	if err := os.Symlink("/etc", filepath.Join(home, "restored-89abcdef")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: snap, Path: "."}); !errors.Is(err, errRestoreExists) {
		t.Fatalf("existing target: %v", err)
	}
	if _, err := s.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: snap, Path: ".", Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	args = resticArgs(d)
	if last := args[len(args)-1]; !slices.Equal(last, []string{"restore", "--target", "/data", "--overwrite", "always", "--", snap + ":/data"}) {
		t.Fatalf("overwrite args = %v", last)
	}
}

func TestForgetBackups(t *testing.T) {
	s, d := newBackupService(t)
	if err := os.MkdirAll(filepath.Join(s.Backups.Root, "shop"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Backups.Root, "shop", "config"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.execFn = func(string, execSpec) (execResult, error) {
		return execResult{Stdout: []byte(`[{"tags":null,"host":"orbiopanel","keep":[{"id":"aaaaaaaa11111111"},{"id":"bbbbbbbb22222222"}],"remove":[{"id":"cccccccc33333333"}]}]
repository contains 3 packs
`)}, nil
	}
	r, err := s.ForgetBackups(context.Background(), &agentv1.ForgetBackupsRequest{Meta: meta(), Account: ref("shop", 20010), Password: testRepoPW, KeepDaily: 7, KeepWeekly: 4, KeepMonthly: 6})
	if err != nil || !slices.Equal(r.GetKeptSnapshotIds(), []string{"aaaaaaaa11111111", "bbbbbbbb22222222"}) {
		t.Fatalf("forget = %v %v", r, err)
	}
	if a := resticArgs(d); len(a) != 1 || !slices.Contains(a[0], "--prune") || !slices.Contains(a[0], "7") {
		t.Fatalf("forget args = %v", a)
	}
}

func TestBackupStagingAndRemove(t *testing.T) {
	s, d := newBackupService(t)
	home := s.host.(*fakeHost).homeDir
	stage := filepath.Join(home, BackupStaging, "databases")
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "shop_wp.sql.gz"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: ref("shop", 20010), CleanupOnly: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(home, BackupStaging)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging folder left:", err)
	}
	if len(d.execs) != 0 {
		t.Fatal("cleanup ran restic")
	}
	// A real backup removes it afterwards too, even when it fails.
	if err := os.MkdirAll(stage, 0o755); err != nil {
		t.Fatal(err)
	}
	d.execFn = func(string, execSpec) (execResult, error) { return execResult{ExitCode: 1}, nil }
	_, _ = s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: ref("shop", 20010), Password: testRepoPW})
	if _, err := os.Lstat(filepath.Join(home, BackupStaging)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging folder left after a backup:", err)
	}

	repo := filepath.Join(s.Backups.Root, "shop")
	if r, err := s.RemoveBackups(ctx, &agentv1.RemoveBackupsRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil || !r.GetRemoved() {
		t.Fatal(r, err)
	}
	if _, err := os.Lstat(repo); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("repo left")
	}
	if r, err := s.RemoveBackups(ctx, &agentv1.RemoveBackupsRequest{Meta: meta(), Account: ref("shop", 20010)}); err != nil || r.GetRemoved() {
		t.Fatal("second remove:", r, err)
	}
}

func testS3() *agentv1.BackupS3 {
	return &agentv1.BackupS3{Endpoint: "s3.example.com", Bucket: "orbio-backups", Prefix: "server1", Region: "eu-west-1", AccessKeyId: "AKIAEXAMPLE", SecretAccessKey: "s3cret/Key+value"}
}

func TestBackupS3(t *testing.T) {
	s, d := newBackupService(t)
	var manifest []byte
	d.execFn = func(_ string, spec execSpec) (execResult, error) {
		switch spec.Cmd[2] {
		case "cat":
			return execResult{ExitCode: 10}, nil // no repository yet
		case "backup":
			var err error
			if manifest, err = os.ReadFile(filepath.Join(s.host.(*fakeHost).homeDir, BackupStaging, "manifest.json")); err != nil {
				t.Log("read manifest:", err)
			}
			return execResult{Stdout: []byte(`{"message_type":"summary","snapshot_id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}` + "\n")}, nil
		}
		return execResult{}, nil
	}
	ctx := context.Background()
	acct := ref("shop", 20010)
	req := &agentv1.BackupAccountRequest{Meta: meta(), Account: acct, Password: testRepoPW, S3: testS3(), Manifest: []byte(`{"account":"shop"}`)}
	if _, err := s.BackupAccount(ctx, req); err != nil {
		t.Fatal(err)
	}
	if string(manifest) != `{"account":"shop"}` {
		t.Errorf("manifest during backup = %q", manifest)
	}
	if _, err := os.Lstat(filepath.Join(s.host.(*fakeHost).homeDir, BackupStaging)); !errors.Is(err, os.ErrNotExist) {
		t.Error("staging left behind")
	}
	if args := resticArgs(d); len(args) != 3 || args[0][0] != "cat" || args[1][0] != "init" || args[2][0] != "backup" {
		t.Fatalf("restic calls = %v", args)
	}
	for _, e := range d.execs {
		for _, want := range []string{"RESTIC_REPOSITORY=s3:https://s3.example.com/orbio-backups/server1/shop", "AWS_ACCESS_KEY_ID=AKIAEXAMPLE", "AWS_SECRET_ACCESS_KEY=s3cret/Key+value", "AWS_DEFAULT_REGION=eu-west-1"} {
			if !slices.Contains(e.Env, want) {
				t.Errorf("env lacks %s: %v", want, e.Env)
			}
		}
	}
	c := d.created[len(d.created)-1]
	if c.Network != "bridge" || len(c.Binds) != 1 || c.Binds[0].Target != "/data" {
		t.Errorf("S3 container: network %q binds %v", c.Network, c.Binds)
	}

	// The keys being refused is its own error; bad destinations are refused first.
	d.execFn = func(string, execSpec) (execResult, error) { return execResult{ExitCode: 1}, nil }
	if _, err := s.BackupAccount(ctx, req); !errors.Is(err, errDestination) {
		t.Errorf("bad keys: %v", err)
	}
	for _, mod := range []func(*agentv1.BackupS3){
		func(d *agentv1.BackupS3) { d.Endpoint = "https://s3.example.com" },
		func(d *agentv1.BackupS3) { d.Endpoint = "s3.example.com/x" },
		func(d *agentv1.BackupS3) { d.Bucket = "A_B" },
		func(d *agentv1.BackupS3) { d.Prefix = "../x" },
		func(d *agentv1.BackupS3) { d.Prefix = "a//b" },
		func(d *agentv1.BackupS3) { d.SecretAccessKey = "has space" },
		func(d *agentv1.BackupS3) { d.AccessKeyId = "" },
		func(d *agentv1.BackupS3) { d.InsecureHttp = true },
	} {
		bad := testS3()
		mod(bad)
		if _, err := s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: acct, Password: testRepoPW, S3: bad}); !errors.Is(err, errBadDestination) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	s.Backups.AllowHTTP = true
	d.execs = nil
	d.execFn = func(string, execSpec) (execResult, error) { return execResult{ExitCode: 10}, nil }
	h := testS3()
	h.InsecureHttp = true
	_, _ = s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: acct, Password: testRepoPW, S3: h})
	if len(d.execs) == 0 || !slices.Contains(d.execs[0].Env, "RESTIC_REPOSITORY=s3:http://s3.example.com/orbio-backups/server1/shop") {
		t.Errorf("http with AllowHTTP: %v", d.execs)
	}
	for _, m := range [][]byte{[]byte("not json"), make([]byte, maxManifest+1)} {
		if _, err := s.BackupAccount(ctx, &agentv1.BackupAccountRequest{Meta: meta(), Account: acct, Password: testRepoPW, Manifest: m}); !errors.Is(err, errInvalidBackup) {
			t.Errorf("manifest refused: %v", err)
		}
	}
}

func TestRestoreIntoStagingAndRemoveS3(t *testing.T) {
	s, d := newBackupService(t)
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	d.execFn = func(_ string, spec execSpec) (execResult, error) {
		if spec.Cmd[2] == "snapshots" {
			return execResult{Stdout: []byte(`[{"id":"` + id + `"},{"id":"bad id"}]` + "\n")}, nil
		}
		return execResult{}, nil
	}
	ctx := context.Background()
	acct := ref("shop", 20010)
	res, err := s.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: id, Path: ".orbio-backup/databases/wp.sql.gz", IntoStaging: true, S3: testS3()})
	if err != nil || res.GetRestoredTo() != ".orbio-backup/restore" {
		t.Fatalf("restore into staging: %v %v", res, err)
	}
	args := resticArgs(d)
	if r := args[len(args)-1]; r[0] != "restore" || r[2] != "/data/.orbio-backup/restore" {
		t.Errorf("restore args %v", r)
	}
	if _, err := s.RestoreBackup(ctx, &agentv1.RestoreBackupRequest{Meta: meta(), Account: acct, Password: testRepoPW, SnapshotId: id, Path: ".", IntoStaging: true, Overwrite: true}); !errors.Is(err, errInvalidBackup) {
		t.Errorf("staging and overwrite: %v", err)
	}
	d.execs = nil
	if _, err := s.RemoveBackups(ctx, &agentv1.RemoveBackupsRequest{Meta: meta(), Account: acct, Password: testRepoPW, S3: testS3()}); err != nil {
		t.Fatal(err)
	}
	args = resticArgs(d)
	if f := args[len(args)-1]; len(f) != 4 || f[0] != "forget" || f[1] != "--prune" || f[3] != id {
		t.Errorf("remove from S3: %v", args)
	}
}
