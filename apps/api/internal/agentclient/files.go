package agentclient

import (
	"context"
	"errors"
	"io"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Time limits of the file calls. Reads of whole files are bounded by the
// caller's context instead (a download may take long).
const (
	fileCallTimeout    = 30 * time.Second
	fileWriteTimeout   = 2 * time.Minute
	fileArchiveTimeout = 10 * time.Minute
)

func (c *Client) call(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

// ListDir lists a folder of the account's home ("" is the home).
func (c *Client) ListDir(ctx context.Context, a Account, path string) (*agentv1.ListDirResponse, error) {
	ctx, cancel := c.call(ctx, fileCallTimeout)
	defer cancel()
	return c.api.ListDir(ctx, &agentv1.ListDirRequest{Meta: Meta(ctx), Account: a.ref(), Path: path})
}

// FileReader streams a file's content.
type FileReader struct {
	Info   *agentv1.FileEntry
	stream agentv1.AgentService_ReadFileClient
	buf    []byte
	cancel context.CancelFunc
}

// Read implements io.Reader.
func (r *FileReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		m, err := r.stream.Recv()
		if err != nil {
			return 0, err // io.EOF at the end
		}
		r.buf = m.GetData()
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// Close ends the stream.
func (r *FileReader) Close() error {
	r.cancel()
	return nil
}

// ReadFile opens a file; maxBytes > 0 refuses larger files. The caller
// must Close the reader.
func (c *Client) ReadFile(ctx context.Context, a Account, path string, maxBytes uint64) (*FileReader, error) {
	ctx, cancel := context.WithCancel(ctx)
	st, err := c.api.ReadFile(ctx, &agentv1.ReadFileRequest{Meta: Meta(ctx), Account: a.ref(), Path: path, MaxBytes: maxBytes})
	if err != nil {
		cancel()
		return nil, err
	}
	first, err := st.Recv()
	if err != nil {
		cancel()
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return &FileReader{Info: first.GetInfo(), stream: st, buf: first.GetData(), cancel: cancel}, nil
}

// WriteFile replaces (or with create, creates) a whole file.
func (c *Client) WriteFile(ctx context.Context, a Account, path string, content []byte, create bool, expectedMtime int64) (*agentv1.FileEntry, error) {
	ctx, cancel := c.call(ctx, fileWriteTimeout)
	defer cancel()
	res, err := c.api.WriteFile(ctx, &agentv1.WriteFileRequest{
		Meta: Meta(ctx), Account: a.ref(), Path: path, Content: content, Create: create, ExpectedMtimeUnixNano: expectedMtime,
	})
	return res.GetInfo(), err
}

// UploadChunk appends data at offset to a staged upload; empty data asks
// how much has arrived.
func (c *Client) UploadChunk(ctx context.Context, a Account, id string, offset uint64, data []byte, maxTotal uint64) (uint64, error) {
	ctx, cancel := c.call(ctx, fileWriteTimeout)
	defer cancel()
	res, err := c.api.UploadChunk(ctx, &agentv1.UploadChunkRequest{
		Meta: Meta(ctx), Account: a.ref(), UploadId: id, Offset: offset, Data: data, MaxTotal: maxTotal,
	})
	return res.GetReceived(), err
}

// FinishUpload moves a complete upload to path.
func (c *Client) FinishUpload(ctx context.Context, a Account, id, path string, size uint64, overwrite bool) (*agentv1.FileEntry, error) {
	ctx, cancel := c.call(ctx, fileWriteTimeout)
	defer cancel()
	res, err := c.api.FinishUpload(ctx, &agentv1.FinishUploadRequest{
		Meta: Meta(ctx), Account: a.ref(), UploadId: id, Path: path, Size: size, Overwrite: overwrite,
	})
	return res.GetInfo(), err
}

// AbortUpload deletes a staged upload.
func (c *Client) AbortUpload(ctx context.Context, a Account, id string) error {
	ctx, cancel := c.call(ctx, fileCallTimeout)
	defer cancel()
	_, err := c.api.AbortUpload(ctx, &agentv1.AbortUploadRequest{Meta: Meta(ctx), Account: a.ref(), UploadId: id})
	return err
}

// MakeDir creates a folder.
func (c *Client) MakeDir(ctx context.Context, a Account, path string) error {
	ctx, cancel := c.call(ctx, fileCallTimeout)
	defer cancel()
	_, err := c.api.MakeDir(ctx, &agentv1.MakeDirRequest{Meta: Meta(ctx), Account: a.ref(), Path: path})
	return err
}

// MovePath renames or moves without replacing anything.
func (c *Client) MovePath(ctx context.Context, a Account, from, to string) error {
	ctx, cancel := c.call(ctx, fileWriteTimeout)
	defer cancel()
	_, err := c.api.MovePath(ctx, &agentv1.MovePathRequest{Meta: Meta(ctx), Account: a.ref(), From: from, To: to})
	return err
}

// ChmodPath sets permission bits (at most 0777).
func (c *Client) ChmodPath(ctx context.Context, a Account, path string, mode uint32) error {
	ctx, cancel := c.call(ctx, fileCallTimeout)
	defer cancel()
	_, err := c.api.ChmodPath(ctx, &agentv1.ChmodPathRequest{Meta: Meta(ctx), Account: a.ref(), Path: path, Mode: mode})
	return err
}

// TrashPaths moves entries to the account's trash.
func (c *Client) TrashPaths(ctx context.Context, a Account, paths []string) ([]string, error) {
	ctx, cancel := c.call(ctx, fileWriteTimeout)
	defer cancel()
	res, err := c.api.TrashPaths(ctx, &agentv1.TrashPathsRequest{Meta: Meta(ctx), Account: a.ref(), Paths: paths})
	return res.GetIds(), err
}

// ListTrash lists the trash, newest first.
func (c *Client) ListTrash(ctx context.Context, a Account) (*agentv1.ListTrashResponse, error) {
	ctx, cancel := c.call(ctx, fileCallTimeout)
	defer cancel()
	return c.api.ListTrash(ctx, &agentv1.ListTrashRequest{Meta: Meta(ctx), Account: a.ref()})
}

// RestoreTrash moves a trash entry back, to "to" or its original path.
func (c *Client) RestoreTrash(ctx context.Context, a Account, id, to string) (string, error) {
	ctx, cancel := c.call(ctx, fileWriteTimeout)
	defer cancel()
	res, err := c.api.RestoreTrash(ctx, &agentv1.RestoreTrashRequest{Meta: Meta(ctx), Account: a.ref(), Id: id, To: to})
	return res.GetPath(), err
}

// DeleteTrash deletes trash entries for good (all of them with all).
func (c *Client) DeleteTrash(ctx context.Context, a Account, ids []string, all bool) (uint32, error) {
	ctx, cancel := c.call(ctx, fileWriteTimeout)
	defer cancel()
	res, err := c.api.DeleteTrash(ctx, &agentv1.DeleteTrashRequest{Meta: Meta(ctx), Account: a.ref(), Ids: ids, All: all})
	return res.GetDeleted(), err
}

// PurgeFiles deletes old trash and abandoned uploads (agent defaults).
func (c *Client) PurgeFiles(ctx context.Context, a Account) (*agentv1.PurgeFilesResponse, error) {
	ctx, cancel := c.call(ctx, fileArchiveTimeout)
	defer cancel()
	return c.api.PurgeFiles(ctx, &agentv1.PurgeFilesRequest{Meta: Meta(ctx), Account: a.ref()})
}

// ArchivePaths zips entries of one folder into dest.
func (c *Client) ArchivePaths(ctx context.Context, a Account, paths []string, dest string) (*agentv1.ArchivePathsResponse, error) {
	ctx, cancel := c.call(ctx, fileArchiveTimeout)
	defer cancel()
	return c.api.ArchivePaths(ctx, &agentv1.ArchivePathsRequest{Meta: Meta(ctx), Account: a.ref(), Paths: paths, Dest: dest})
}

// ExtractArchive unpacks a zip file into a new folder.
func (c *Client) ExtractArchive(ctx context.Context, a Account, path, dest string) (*agentv1.ExtractArchiveResponse, error) {
	ctx, cancel := c.call(ctx, fileArchiveTimeout)
	defer cancel()
	return c.api.ExtractArchive(ctx, &agentv1.ExtractArchiveRequest{Meta: Meta(ctx), Account: a.ref(), Path: path, Dest: dest})
}
