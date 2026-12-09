package commands

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/pathsafe"
)

const filesPasswd = basePasswd + "h_site:x:20010:20010::/srv/acc/site:/usr/sbin/nologin\n"

// newFilesService returns a service whose account "site" (uid 20010) has
// a real, empty home directory.
func newFilesService(t *testing.T) (*Service, string) {
	t.Helper()
	s, h := newTestService(t)
	if err := os.WriteFile(filepath.Join(s.EtcRoot, "passwd"), []byte(filesPasswd), 0o600); err != nil {
		t.Fatal(err)
	}
	h.homeDir = t.TempDir()
	return s, h.homeDir
}

func site() *agentv1.AccountRef { return ref("site", 20010) }

func wantMsg(t *testing.T, err error, msg string) {
	t.Helper()
	if st, _ := status.FromError(err); err == nil || st.Message() != msg {
		t.Fatalf("err = %v, want %q", err, msg)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, home, rel, content string) {
	t.Helper()
	p := filepath.Join(home, rel)
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, []byte(content), 0o644))
}

func read(t *testing.T, home, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, rel))
	must(t, err)
	return string(b)
}

func names(es []*agentv1.FileEntry) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.GetName())
	}
	return out
}

func TestFilesAccountChecks(t *testing.T) {
	s, _ := newFilesService(t)
	ctx := context.Background()
	_, err := s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: ref("nobody", 20011), Path: ""})
	wantMsg(t, err, "account_missing")
	_, err = s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: ref("site", 20012), Path: ""})
	if err == nil {
		t.Fatal("wrong uid accepted")
	}
	s.host.(*fakeHost).root = false
	_, err = s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: site(), Path: ""})
	if err == nil {
		t.Fatal("ran without root")
	}
}

func TestListDir(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	put(t, home, "b.txt", "bb")
	put(t, home, "A.txt", "a")
	put(t, home, "public_html/index.html", "hi")
	must(t, os.Symlink("b.txt", filepath.Join(home, "link")))
	must(t, os.WriteFile(filepath.Join(home, "bad\xff"), nil, 0o644))

	res, err := s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: site(), Path: ""})
	must(t, err)
	if got := names(res.GetEntries()); !slices.Equal(got, []string{"public_html", "A.txt", "b.txt", "link"}) {
		t.Fatalf("names = %v", got)
	}
	if res.GetHidden() != 1 {
		t.Fatalf("hidden = %d", res.GetHidden())
	}
	l := res.GetEntries()[3]
	if l.GetKind() != agentv1.FileKind_FILE_KIND_SYMLINK || l.GetLinkTarget() != "b.txt" {
		t.Fatalf("link = %v", l)
	}
	if b := res.GetEntries()[2]; b.GetSize() != 2 || b.GetMode() != 0o644 {
		t.Fatalf("b.txt = %v", b)
	}

	_, err = s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: site(), Path: "b.txt"})
	wantMsg(t, err, "not_a_directory")
	_, err = s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: site(), Path: "missing"})
	wantMsg(t, err, "path_not_found")
	for _, bad := range []string{"/etc", "../x", "a/../../x", "a\\b"} {
		_, err = s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: site(), Path: bad})
		wantMsg(t, err, "invalid_path")
	}
}

func TestSymlinksCannotLeaveHome(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	outside := t.TempDir()
	put(t, outside, "secret", "s3cret")
	must(t, os.Symlink(outside, filepath.Join(home, "out")))
	must(t, os.Symlink("../"+filepath.Base(outside)+"/secret", filepath.Join(home, "rel")))

	_, err := s.ListDir(ctx, &agentv1.ListDirRequest{Meta: meta(), Account: site(), Path: "out"})
	wantMsg(t, err, "invalid_path")
	err = s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: "out/secret"}, &fakeReadStream{ctx: ctx})
	wantMsg(t, err, "invalid_path")
	err = s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: "rel"}, &fakeReadStream{ctx: ctx})
	if err == nil {
		t.Fatal("read through a symlink leaving the home")
	}
	_, err = s.WriteFile(ctx, &agentv1.WriteFileRequest{Meta: meta(), Account: site(), Path: "out/new", Content: []byte("x"), Create: true})
	wantMsg(t, err, "invalid_path")
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Fatal("wrote outside the home")
	}
	_, err = s.MovePath(ctx, &agentv1.MovePathRequest{Meta: meta(), Account: site(), From: "out/secret", To: "stolen"})
	wantMsg(t, err, "invalid_path")
}

type fakeReadStream struct {
	grpc.ServerStream
	ctx  context.Context
	msgs []*agentv1.ReadFileResponse
}

func (f *fakeReadStream) Context() context.Context { return f.ctx }
func (f *fakeReadStream) Send(m *agentv1.ReadFileResponse) error {
	f.msgs = append(f.msgs, m)
	return nil
}

func TestReadFile(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	big := strings.Repeat("x", readChunkBytes+10)
	put(t, home, "big.txt", big)
	st := &fakeReadStream{ctx: ctx}
	must(t, s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: "big.txt"}, st))
	if len(st.msgs) != 3 || st.msgs[0].GetInfo().GetSize() != uint64(len(big)) {
		t.Fatalf("messages = %d, info = %v", len(st.msgs), st.msgs[0].GetInfo())
	}
	var got []byte
	for _, m := range st.msgs[1:] {
		got = append(got, m.GetData()...)
	}
	if string(got) != big {
		t.Fatal("content differs")
	}

	err := s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: "big.txt", MaxBytes: 10}, &fakeReadStream{ctx: ctx})
	wantMsg(t, err, "file_too_large")
	must(t, os.Mkdir(filepath.Join(home, "d"), 0o755))
	err = s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: "d"}, &fakeReadStream{ctx: ctx})
	wantMsg(t, err, "not_a_file")
	err = s.ReadFile(&agentv1.ReadFileRequest{Meta: meta(), Account: site(), Path: ""}, &fakeReadStream{ctx: ctx})
	wantMsg(t, err, "not_a_file")
}

func TestWriteFile(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	w := func(p, content string, create bool, mtime int64) (*agentv1.WriteFileResponse, error) {
		return s.WriteFile(ctx, &agentv1.WriteFileRequest{Meta: meta(), Account: site(), Path: p, Content: []byte(content), Create: create, ExpectedMtimeUnixNano: mtime})
	}
	res, err := w("new.txt", "one", true, 0)
	must(t, err)
	if read(t, home, "new.txt") != "one" || res.GetInfo().GetMode() != 0o644 {
		t.Fatalf("info = %v", res.GetInfo())
	}
	_, err = w("new.txt", "two", true, 0)
	wantMsg(t, err, "path_exists")

	must(t, os.Chmod(filepath.Join(home, "new.txt"), 0o600))
	_, err = w("new.txt", "two", false, res.GetInfo().GetMtimeUnixNano()+1)
	wantMsg(t, err, "file_changed")
	res, err = w("new.txt", "two", false, res.GetInfo().GetMtimeUnixNano())
	must(t, err)
	if read(t, home, "new.txt") != "two" || res.GetInfo().GetMode() != 0o600 {
		t.Fatalf("replace kept mode? %v", res.GetInfo())
	}

	must(t, os.Symlink("new.txt", filepath.Join(home, "ln")))
	_, err = w("ln", "x", false, 0)
	wantMsg(t, err, "path_is_symlink")
	must(t, os.Mkdir(filepath.Join(home, "dir"), 0o755))
	_, err = w("dir", "x", false, 0)
	wantMsg(t, err, "not_a_file")
	for _, p := range []string{"", "tmp/x", "trash/x", "tmp", "logs"} {
		_, err = w(p, "x", true, 0)
		wantMsg(t, err, "reserved_path")
	}
	_, err = w("nodir/x", "x", true, 0)
	wantMsg(t, err, "path_not_found")
	_, err = s.WriteFile(ctx, &agentv1.WriteFileRequest{Meta: meta(), Account: site(), Path: "huge", Content: make([]byte, maxEditBytes+1)})
	wantMsg(t, err, "file_too_large")

	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".orbio-") {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
}

const upID = "0d4c3b2a-1111-4222-8333-944445555666"

func TestUploads(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	chunk := func(off uint64, data string, max uint64) (*agentv1.UploadChunkResponse, error) {
		return s.UploadChunk(ctx, &agentv1.UploadChunkRequest{Meta: meta(), Account: site(), UploadId: upID, Offset: off, Data: []byte(data), MaxTotal: max})
	}
	finish := func(p string, size uint64, overwrite bool) (*agentv1.FinishUploadResponse, error) {
		return s.FinishUpload(ctx, &agentv1.FinishUploadRequest{Meta: meta(), Account: site(), UploadId: upID, Path: p, Size: size, Overwrite: overwrite})
	}

	_, err := chunk(5, "x", 0)
	wantMsg(t, err, "upload_not_found")
	res, err := chunk(0, "hello ", 0)
	must(t, err)
	if res.GetReceived() != 6 {
		t.Fatalf("received = %d", res.GetReceived())
	}
	fi, err := os.Stat(filepath.Join(home, "tmp"))
	must(t, err)
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("tmp mode = %v", fi.Mode())
	}
	_, err = chunk(3, "x", 0)
	wantMsg(t, err, "upload_offset_mismatch")
	res, err = chunk(0, "", 0)
	must(t, err)
	if res.GetReceived() != 6 {
		t.Fatalf("status received = %d", res.GetReceived())
	}
	_, err = chunk(6, "world", 0)
	must(t, err)

	_, err = finish("up.txt", 5, false)
	wantMsg(t, err, "upload_incomplete")
	_, err = finish("tmp/up.txt", 11, false)
	wantMsg(t, err, "reserved_path")
	put(t, home, "up.txt", "old")
	_, err = finish("up.txt", 11, false)
	wantMsg(t, err, "path_exists")
	out, err := finish("up.txt", 11, true)
	must(t, err)
	if read(t, home, "up.txt") != "hello world" || out.GetInfo().GetMode() != 0o644 {
		t.Fatalf("info = %v", out.GetInfo())
	}
	_, err = finish("up.txt", 11, true)
	wantMsg(t, err, "upload_not_found")

	_, err = chunk(0, "12345", 4)
	wantMsg(t, err, "upload_too_large")
	if _, err := os.Stat(filepath.Join(home, uploadPart(upID))); err == nil {
		t.Fatal("oversized upload kept")
	}
	_, err = chunk(0, "abc", 0)
	must(t, err)
	_, err = s.AbortUpload(ctx, &agentv1.AbortUploadRequest{Meta: meta(), Account: site(), UploadId: upID})
	must(t, err)
	if _, err := os.Stat(filepath.Join(home, uploadPart(upID))); err == nil {
		t.Fatal("aborted upload kept")
	}
	_, err = s.UploadChunk(ctx, &agentv1.UploadChunkRequest{Meta: meta(), Account: site(), UploadId: "../../x", Data: []byte("x")})
	wantMsg(t, err, "invalid_upload")
}

func TestManagedFolderBlocked(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	elsewhere := t.TempDir()
	must(t, os.Symlink(elsewhere, filepath.Join(home, "tmp")))
	_, err := s.UploadChunk(ctx, &agentv1.UploadChunkRequest{Meta: meta(), Account: site(), UploadId: upID, Data: []byte("x")})
	wantMsg(t, err, "managed_folder_blocked")
	put(t, home, "trash", "not a folder")
	put(t, home, "f", "x")
	_, err = s.TrashPaths(ctx, &agentv1.TrashPathsRequest{Meta: meta(), Account: site(), Paths: []string{"f"}})
	wantMsg(t, err, "managed_folder_blocked")
}

func TestMakeMoveChmod(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	_, err := s.MakeDir(ctx, &agentv1.MakeDirRequest{Meta: meta(), Account: site(), Path: "a"})
	must(t, err)
	if fi, _ := os.Stat(filepath.Join(home, "a")); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	_, err = s.MakeDir(ctx, &agentv1.MakeDirRequest{Meta: meta(), Account: site(), Path: "a"})
	wantMsg(t, err, "path_exists")
	_, err = s.MakeDir(ctx, &agentv1.MakeDirRequest{Meta: meta(), Account: site(), Path: "x/y"})
	wantMsg(t, err, "path_not_found")

	put(t, home, "f.txt", "f")
	put(t, home, "g.txt", "g")
	mv := func(from, to string) error {
		_, err := s.MovePath(ctx, &agentv1.MovePathRequest{Meta: meta(), Account: site(), From: from, To: to})
		return err
	}
	wantMsg(t, mv("f.txt", "g.txt"), "path_exists")
	wantMsg(t, mv("a", "a/b"), "invalid_path")
	wantMsg(t, mv("logs", "x"), "reserved_path")
	wantMsg(t, mv("f.txt", "trash/f"), "reserved_path")
	must(t, mv("f.txt", "a/f.txt"))
	if read(t, home, "a/f.txt") != "f" {
		t.Fatal("not moved")
	}

	chmod := func(p string, m uint32) error {
		_, err := s.ChmodPath(ctx, &agentv1.ChmodPathRequest{Meta: meta(), Account: site(), Path: p, Mode: m})
		return err
	}
	must(t, chmod("g.txt", 0o600))
	if fi, _ := os.Stat(filepath.Join(home, "g.txt")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	wantMsg(t, chmod("g.txt", 0o4755), "invalid_mode")
	must(t, os.Symlink("g.txt", filepath.Join(home, "ln")))
	wantMsg(t, chmod("ln", 0o777), "path_is_symlink")
	wantMsg(t, chmod("", 0o777), "reserved_path")
}

func TestTrash(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	put(t, home, "site/a.txt", "a")
	put(t, home, "site/sub/b.txt", "b")
	tr, err := s.TrashPaths(ctx, &agentv1.TrashPathsRequest{Meta: meta(), Account: site(), Paths: []string{"site/a.txt", "site/sub"}})
	must(t, err)
	if len(tr.GetIds()) != 2 {
		t.Fatalf("ids = %v", tr.GetIds())
	}
	if _, err := os.Stat(filepath.Join(home, "site/sub")); err == nil {
		t.Fatal("not trashed")
	}
	if fi, _ := os.Stat(filepath.Join(home, "trash")); fi.Mode().Perm() != 0o700 {
		t.Fatalf("trash mode = %v", fi.Mode())
	}

	list, err := s.ListTrash(ctx, &agentv1.ListTrashRequest{Meta: meta(), Account: site()})
	must(t, err)
	if len(list.GetEntries()) != 2 || list.GetEntries()[0].GetOriginalPath() != "site/sub" || list.GetEntries()[0].GetKind() != agentv1.FileKind_FILE_KIND_DIR {
		t.Fatalf("list = %v", list.GetEntries())
	}

	// Restoring recreates missing parents.
	must(t, os.RemoveAll(filepath.Join(home, "site")))
	rs, err := s.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: meta(), Account: site(), Id: tr.GetIds()[1]})
	must(t, err)
	if rs.GetPath() != "site/sub" || read(t, home, "site/sub/b.txt") != "b" {
		t.Fatalf("restored to %q", rs.GetPath())
	}
	_, err = s.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: meta(), Account: site(), Id: tr.GetIds()[1]})
	wantMsg(t, err, "trash_not_found")
	put(t, home, "site/a.txt", "new")
	_, err = s.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: meta(), Account: site(), Id: tr.GetIds()[0]})
	wantMsg(t, err, "path_exists")
	rs, err = s.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: meta(), Account: site(), Id: tr.GetIds()[0], To: "site/a-old.txt"})
	must(t, err)
	if read(t, home, rs.GetPath()) != "a" {
		t.Fatal("restore elsewhere")
	}

	// An edited metadata file pointing outside is ignored.
	put(t, home, "x", "x")
	tr, err = s.TrashPaths(ctx, &agentv1.TrashPathsRequest{Meta: meta(), Account: site(), Paths: []string{"x"}})
	must(t, err)
	bad, _ := json.Marshal(trashMeta{Path: "../../etc/x"})
	must(t, os.WriteFile(filepath.Join(home, "trash", tr.GetIds()[0]+".json"), bad, 0o600))
	_, err = s.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: meta(), Account: site(), Id: tr.GetIds()[0]})
	wantMsg(t, err, "trash_not_found")
	_, err = s.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: meta(), Account: site(), Id: "../x"})
	wantMsg(t, err, "trash_not_found")

	del, err := s.DeleteTrash(ctx, &agentv1.DeleteTrashRequest{Meta: meta(), Account: site(), All: true})
	must(t, err)
	if del.GetDeleted() != 1 {
		t.Fatalf("deleted = %d", del.GetDeleted())
	}
	_, err = s.DeleteTrash(ctx, &agentv1.DeleteTrashRequest{Meta: meta(), Account: site()})
	wantMsg(t, err, "too_many_entries")
	_, err = s.TrashPaths(ctx, &agentv1.TrashPathsRequest{Meta: meta(), Account: site(), Paths: []string{"trash"}})
	wantMsg(t, err, "reserved_path")
}

func TestPurgeFiles(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	old := newTrashID(time.Now().Add(-8 * 24 * time.Hour))
	fresh := newTrashID(time.Now())
	for _, id := range []string{old, fresh} {
		put(t, home, "trash/"+id+"/f", "x")
		b, _ := json.Marshal(trashMeta{Path: "f"})
		put(t, home, "trash/"+id+".json", string(b))
	}
	put(t, home, uploadPart(upID), "stale")
	past := time.Now().Add(-25 * time.Hour)
	must(t, os.Chtimes(filepath.Join(home, uploadPart(upID)), past, past))
	put(t, home, "tmp/orbio-uploads/aaaaaaaa-1111-4222-8333-944445555666.part", "fresh")

	res, err := s.PurgeFiles(ctx, &agentv1.PurgeFilesRequest{Meta: meta(), Account: site()})
	must(t, err)
	if res.GetTrashDeleted() != 1 || res.GetUploadsDeleted() != 1 {
		t.Fatalf("purge = %v", res)
	}
	if _, err := os.Stat(filepath.Join(home, "trash", fresh)); err != nil {
		t.Fatal("fresh trash deleted")
	}
	// A tiny age is raised to the minimum.
	res, err = s.PurgeFiles(ctx, &agentv1.PurgeFilesRequest{Meta: meta(), Account: site(), TrashOlderThanSeconds: 1, UploadsOlderThanSeconds: 1})
	must(t, err)
	if res.GetTrashDeleted() != 0 || res.GetUploadsDeleted() != 0 {
		t.Fatalf("purge with tiny ages = %v", res)
	}
}

func TestArchiveRoundTrip(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	put(t, home, "site/a.txt", "alpha")
	put(t, home, "site/sub/b.txt", "beta")
	must(t, os.Chmod(filepath.Join(home, "site/sub/b.txt"), 0o755))
	must(t, os.Symlink("/etc/passwd", filepath.Join(home, "site/sub/pw")))
	put(t, home, "other/c.txt", "c")

	_, err := s.ArchivePaths(ctx, &agentv1.ArchivePathsRequest{Meta: meta(), Account: site(), Paths: []string{"site/a.txt", "other/c.txt"}, Dest: "x.zip"})
	wantMsg(t, err, "archive_mixed_folders")
	ar, err := s.ArchivePaths(ctx, &agentv1.ArchivePathsRequest{Meta: meta(), Account: site(), Paths: []string{"site/a.txt", "site/sub"}, Dest: "site/backup.zip"})
	must(t, err)
	if ar.GetFiles() != 2 || ar.GetSkipped() != 1 || ar.GetInfo().GetSize() == 0 {
		t.Fatalf("archive = %v", ar)
	}
	_, err = s.ArchivePaths(ctx, &agentv1.ArchivePathsRequest{Meta: meta(), Account: site(), Paths: []string{"site/a.txt"}, Dest: "site/backup.zip"})
	wantMsg(t, err, "path_exists")
	// Archiving the folder that will hold the archive leaves out the archive.
	ar, err = s.ArchivePaths(ctx, &agentv1.ArchivePathsRequest{Meta: meta(), Account: site(), Paths: []string{"site"}, Dest: "site/all.zip"})
	must(t, err)
	if ar.GetFiles() != 3 {
		t.Fatalf("files = %d", ar.GetFiles())
	}

	ex, err := s.ExtractArchive(ctx, &agentv1.ExtractArchiveRequest{Meta: meta(), Account: site(), Path: "site/backup.zip", Dest: "restored"})
	must(t, err)
	if ex.GetFiles() != 2 || read(t, home, "restored/a.txt") != "alpha" || read(t, home, "restored/sub/b.txt") != "beta" {
		t.Fatalf("extract = %v", ex)
	}
	if fi, _ := os.Stat(filepath.Join(home, "restored/sub/b.txt")); fi.Mode().Perm() != 0o755 {
		t.Fatalf("exec mode lost: %v", fi.Mode())
	}
	_, err = s.ExtractArchive(ctx, &agentv1.ExtractArchiveRequest{Meta: meta(), Account: site(), Path: "site/backup.zip", Dest: "restored"})
	wantMsg(t, err, "path_exists")
	_, err = s.ExtractArchive(ctx, &agentv1.ExtractArchiveRequest{Meta: meta(), Account: site(), Path: "site/a.txt", Dest: "bad"})
	wantMsg(t, err, "archive_invalid")
}

func writeZip(t *testing.T, home, rel string, add func(*zip.Writer)) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add(zw)
	must(t, zw.Close())
	put(t, home, rel, buf.String())
}

func TestExtractRejectsUnsafeArchives(t *testing.T) {
	s, home := newFilesService(t)
	ctx := context.Background()
	extract := func(src string) error {
		_, err := s.ExtractArchive(ctx, &agentv1.ExtractArchiveRequest{Meta: meta(), Account: site(), Path: src, Dest: "out"})
		return err
	}
	for i, name := range []string{"../evil.txt", "/abs.txt", "a/../../evil", `..\evil`, "ok/\x01bad"} {
		rel := "slip" + string(rune('a'+i)) + ".zip"
		writeZip(t, home, rel, func(zw *zip.Writer) {
			w, _ := zw.Create("fine.txt")
			_, _ = w.Write([]byte("x"))
			w, _ = zw.CreateHeader(&zip.FileHeader{Name: name})
			_, _ = w.Write([]byte("x"))
		})
		wantMsg(t, extract(rel), "archive_unsafe")
		if _, err := os.Stat(filepath.Join(home, "out")); err == nil {
			t.Fatalf("%q: folder created", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(home), "evil.txt")); err == nil {
		t.Fatal("zip slip")
	}

	writeZip(t, home, "bomb.zip", func(zw *zip.Writer) {
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: "zeros", Method: zip.Deflate})
		_, _ = w.Write(make([]byte, 20<<20))
	})
	wantMsg(t, extract("bomb.zip"), "archive_too_large")

	writeZip(t, home, "link.zip", func(zw *zip.Writer) {
		h := &zip.FileHeader{Name: "pw"}
		h.SetMode(os.ModeSymlink | 0o777)
		w, _ := zw.CreateHeader(h)
		_, _ = w.Write([]byte("/etc/passwd"))
		w, _ = zw.Create("dir/f.txt")
		_, _ = w.Write([]byte("f"))
	})
	ex, err := s.ExtractArchive(ctx, &agentv1.ExtractArchiveRequest{Meta: meta(), Account: site(), Path: "link.zip", Dest: "out"})
	must(t, err)
	if ex.GetSkipped() != 1 || ex.GetFiles() != 1 {
		t.Fatalf("extract = %v", ex)
	}
	if _, err := os.Lstat(filepath.Join(home, "out/pw")); err == nil {
		t.Fatal("symlink extracted")
	}
}

func FuzzArchiveName(f *testing.F) {
	for _, s := range []string{"a.txt", "dir/", "../x", "/x", `a\..\..\x`, "a//b", "./a", "a/./b", "\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		name, _, err := archiveName(raw)
		if err != nil {
			return
		}
		c, cerr := pathsafe.Clean(name)
		if cerr != nil || c != name || c == "." || strings.HasPrefix(name, "/") || slices.Contains(strings.Split(name, "/"), "..") {
			t.Fatalf("archiveName(%q) = %q accepted", raw, name)
		}
	})
}
