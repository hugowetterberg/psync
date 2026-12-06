package localapi

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"github.com/hugowetterberg/psync/internal/activity"
	"github.com/hugowetterberg/psync/internal/filesync"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
	"github.com/hugowetterberg/psync/internal/gen/psync/local/v1/localv1connect"
	"github.com/hugowetterberg/psync/internal/index"
	"github.com/hugowetterberg/psync/internal/scanner"
)

var folderIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// FolderService implements localv1connect.FolderServiceHandler.
type FolderService struct {
	ix       *index.Index
	scanner  *scanner.Scanner
	activity *activity.Manager
	sync     *filesync.Engine
	logger   *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

var _ localv1connect.FolderServiceHandler = (*FolderService)(nil)

// NewFolderService creates the service.
func NewFolderService(
	ix *index.Index, sc *scanner.Scanner, act *activity.Manager, engine *filesync.Engine,
	logger *slog.Logger,
) *FolderService {
	ctx, cancel := context.WithCancel(context.Background())

	return &FolderService{
		ix: ix, scanner: sc, activity: act, sync: engine, logger: logger,
		ctx: ctx, cancel: cancel,
	}
}

// Close stops the scans a new folder started, and waits for them.
func (s *FolderService) Close() {
	s.cancel()
	s.wg.Wait()
}

// scanNew indexes a folder that was just registered, so that its projects
// reach the peers now rather than when the activity manager first gets to
// them.
func (s *FolderService) scanNew(f index.Folder) {
	s.wg.Go(func() {
		_, err := s.scanner.ScanFolder(s.ctx, f)
		if err != nil && s.ctx.Err() == nil {
			s.logger.Warn("scan new parent folder", "folder_id", f.FolderID, "err", err)
		}

		s.sync.Notify()
	})
}

// AddFolder implements localv1connect.FolderServiceHandler.
func (s *FolderService) AddFolder(
	ctx context.Context, req *localv1.AddFolderRequest,
) (*localv1.AddFolderResponse, error) {
	dir, err := resolveDir(req.GetPath(), false)
	if err != nil {
		return nil, err
	}

	id, err := newFolderID()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	f, err := s.register(ctx, id, dir)
	if err != nil {
		return nil, err
	}

	return &localv1.AddFolderResponse{Folder: folderProto(f)}, nil
}

// JoinFolder implements localv1connect.FolderServiceHandler.
func (s *FolderService) JoinFolder(
	ctx context.Context, req *localv1.JoinFolderRequest,
) (*localv1.JoinFolderResponse, error) {
	id := req.GetFolderId()
	if !folderIDPattern.MatchString(id) {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("%q is not a folder ID", id))
	}

	dir, err := resolveDir(req.GetPath(), true)
	if err != nil {
		return nil, err
	}

	f, err := s.register(ctx, id, dir)
	if err != nil {
		return nil, err
	}

	return &localv1.JoinFolderResponse{Folder: folderProto(f)}, nil
}

// register adds the folder, unless it overlaps one that exists, and tells
// the daemon about it.
func (s *FolderService) register(ctx context.Context, id, dir string) (index.Folder, error) {
	folders, err := s.ix.Folders(ctx)
	if err != nil {
		return index.Folder{}, connect.NewError(connect.CodeInternal, err)
	}

	for _, f := range folders {
		switch {
		case f.FolderID == id && f.Path == dir:
			return f, nil
		case f.FolderID == id:
			return index.Folder{}, connect.NewError(connect.CodeAlreadyExists,
				fmt.Errorf("folder %s is already at %s", id, f.Path))
		case within(f.Path, dir) || within(dir, f.Path):
			return index.Folder{}, connect.NewError(connect.CodeAlreadyExists,
				fmt.Errorf("%s overlaps the parent folder %s", dir, f.Path))
		}
	}

	err = scanner.PrepareFolder(dir)
	if err != nil {
		return index.Folder{}, connect.NewError(connect.CodeFailedPrecondition, err)
	}

	f, err := s.ix.AddFolder(ctx, id, dir)
	if err != nil {
		return index.Folder{}, connect.NewError(connect.CodeInternal, err)
	}

	err = s.activity.SyncFolders(ctx)
	if err != nil {
		return index.Folder{}, connect.NewError(connect.CodeInternal, err)
	}

	s.scanNew(f)
	s.sync.Wake()

	return f, nil
}

// ListFolders implements localv1connect.FolderServiceHandler.
func (s *FolderService) ListFolders(
	ctx context.Context, _ *localv1.ListFoldersRequest,
) (*localv1.ListFoldersResponse, error) {
	folders, err := s.ix.Folders(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	var res localv1.ListFoldersResponse

	for _, f := range folders {
		res.Folders = append(res.Folders, folderProto(f))
	}

	return &res, nil
}

// OptOutProject implements localv1connect.FolderServiceHandler.
func (s *FolderService) OptOutProject(
	ctx context.Context, req *localv1.OptOutProjectRequest,
) (*localv1.OptOutProjectResponse, error) {
	err := s.sync.OptOut(ctx, req.GetFolderId(), req.GetProject())
	if err != nil {
		return nil, projectError(err)
	}

	return &localv1.OptOutProjectResponse{}, nil
}

// OptInProject implements localv1connect.FolderServiceHandler.
func (s *FolderService) OptInProject(
	ctx context.Context, req *localv1.OptInProjectRequest,
) (*localv1.OptInProjectResponse, error) {
	err := s.sync.OptIn(ctx, req.GetFolderId(), req.GetProject())
	if err != nil {
		return nil, projectError(err)
	}

	return &localv1.OptInProjectResponse{}, nil
}

func projectError(err error) error {
	if errors.Is(err, index.ErrNotFound) {
		return connect.NewError(connect.CodeNotFound, err)
	}

	return connect.NewError(connect.CodeInternal, err)
}

func folderProto(f index.Folder) *localv1.Folder {
	return &localv1.Folder{FolderId: f.FolderID, Path: f.Path}
}

// resolveDir makes a path absolute and resolves its symlinks, so that
// overlap between folders is judged on the real tree. With create, a
// missing directory is made.
func resolveDir(p string, create bool) (string, error) {
	if !filepath.IsAbs(p) {
		return "", connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("the path %q is not absolute", p))
	}

	p = filepath.Clean(p)

	if create {
		err := os.MkdirAll(p, 0o755)
		if err != nil {
			return "", connect.NewError(connect.CodeFailedPrecondition, err)
		}
	}

	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, err)
	}

	info, err := os.Stat(real)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, err)
	}

	if !info.IsDir() {
		return "", connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("%s is not a directory", p))
	}

	return real, nil
}

// within reports whether p is dir or below it.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func newFolderID() (string, error) {
	b := make([]byte, 10)

	_, err := rand.Read(b)
	if err != nil {
		return "", fmt.Errorf("generate folder ID: %w", err)
	}

	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)), nil
}
