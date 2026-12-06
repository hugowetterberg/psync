package localapi

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/hugowetterberg/psync/internal/filesync"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
	"github.com/hugowetterberg/psync/internal/gen/psync/local/v1/localv1connect"
	"github.com/hugowetterberg/psync/internal/index"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ConflictService implements localv1connect.ConflictServiceHandler on top
// of file sync.
type ConflictService struct {
	sync *filesync.Engine
}

var _ localv1connect.ConflictServiceHandler = (*ConflictService)(nil)

// NewConflictService creates the service.
func NewConflictService(sync *filesync.Engine) *ConflictService {
	return &ConflictService{sync: sync}
}

// ListConflicts implements localv1connect.ConflictServiceHandler.
func (s *ConflictService) ListConflicts(
	ctx context.Context, req *localv1.ListConflictsRequest,
) (*localv1.ListConflictsResponse, error) {
	list, err := s.sync.Conflicts(ctx, req.GetIncludeResolved())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	res := localv1.ListConflictsResponse{}

	for _, c := range list {
		res.Conflicts = append(res.Conflicts, &localv1.Conflict{
			Id:         c.ID,
			FolderId:   c.FolderID,
			Project:    c.Project,
			Path:       c.Path,
			Reason:     c.Reason,
			Stored:     c.Stored,
			LoserPeer:  c.LoserPeer,
			WinnerPeer: c.WinnerPeer,
			Resolved:   c.Resolved,
			Created:    timestamppb.New(c.Created),
		})
	}

	return &res, nil
}

// ResolveConflict implements localv1connect.ConflictServiceHandler.
func (s *ConflictService) ResolveConflict(
	ctx context.Context, req *localv1.ResolveConflictRequest,
) (*localv1.ResolveConflictResponse, error) {
	var how filesync.Resolution

	switch req.GetResolution() {
	case localv1.ConflictResolution_CONFLICT_RESOLUTION_KEEP_CURRENT:
		how = filesync.KeepCurrent
	case localv1.ConflictResolution_CONFLICT_RESOLUTION_RESTORE_LOSER:
		how = filesync.RestoreLoser
	case localv1.ConflictResolution_CONFLICT_RESOLUTION_KEEP_BOTH:
		how = filesync.KeepBoth
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument,
			errors.New("choose a resolution"))
	}

	written, err := s.sync.ResolveConflict(ctx, req.GetId(), how)
	if errors.Is(err, index.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}

	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}

	return &localv1.ResolveConflictResponse{Written: written}, nil
}
