package localapi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
	"github.com/hugowetterberg/psync/internal/gen/psync/local/v1/localv1connect"
	"github.com/hugowetterberg/psync/internal/history"
	"github.com/hugowetterberg/psync/internal/peering"
	"github.com/hugowetterberg/psync/internal/rules"
	"github.com/hugowetterberg/psync/internal/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// StatusService implements localv1connect.StatusServiceHandler.
type StatusService struct {
	info    DaemonInfo
	status  *status.Collector
	history *history.Store
	peers   *peering.Service
	peer    *PeerService
	rules   *rules.Store
	changes ChangeSource

	stopOnce sync.Once
	stopping chan struct{}
}

// ChangeSource returns channels of which at least one is closed when the
// sync summary may have changed. WatchSyncSummary waits on them.
type ChangeSource func() []<-chan struct{}

// How WatchSyncSummary paces itself: it waits watchSettle after a change
// for the rest of a burst, works the summary out at most once every
// watchMinInterval, and at least once every watchFallback, for what no
// change source covers, such as a disk going away. Working the summary
// out costs a few milliseconds of CPU on a folder of 100,000 files, so
// while sync is busy this is at most about 1% of a core, and nothing
// while it is idle.
const (
	watchSettle      = 150 * time.Millisecond
	watchMinInterval = 500 * time.Millisecond
	watchFallback    = 30 * time.Second
)

var _ localv1connect.StatusServiceHandler = (*StatusService)(nil)

// NewStatusService creates the service.
func NewStatusService(
	info DaemonInfo, collector *status.Collector, hist *history.Store, peers *peering.Service,
	ruleStore *rules.Store,
) *StatusService {
	return &StatusService{
		info: info, status: collector, history: hist, peers: peers,
		peer: NewPeerService(peers), rules: ruleStore, stopping: make(chan struct{}),
	}
}

// GetStatus implements localv1connect.StatusServiceHandler.
func (s *StatusService) GetStatus(
	ctx context.Context, req *localv1.GetStatusRequest,
) (*localv1.GetStatusResponse, error) {
	collect := s.status.Collect
	if req.GetSkipStaleLocks() {
		collect = s.status.CollectQuick
	}

	rep, err := collect(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	res := localv1.GetStatusResponse{
		Id:      s.info.ID,
		Name:    s.info.Name,
		Version: s.info.Version,
	}

	for _, p := range rep.Peers {
		res.Peers = append(res.Peers, &localv1.PeerStatus{
			Peer: s.peer.peerProto(p.Peer), Connected: p.Connected,
		})
	}

	for _, f := range rep.Folders {
		fp := localv1.FolderStatus{
			FolderId: f.FolderID, Path: f.Path, Prepared: f.Prepared, FirstScan: f.FirstScan,
		}

		for _, p := range f.Projects {
			fp.Projects = append(fp.Projects, projectStatusProto(p, rep.PeerNames))
		}

		res.Folders = append(res.Folders, &fp)
	}

	for _, c := range rep.Conflicts {
		res.Conflicts = append(res.Conflicts, &localv1.ConflictStatus{
			Id: c.ID, FolderId: c.FolderID, Project: c.Project, Path: c.Path,
			Reason:         c.Reason,
			LoserPeer:      c.LoserPeer,
			LoserPeerName:  rep.PeerNames[c.LoserPeer],
			WinnerPeer:     c.WinnerPeer,
			WinnerPeerName: rep.PeerNames[c.WinnerPeer],
			Created:        timestamppb.New(c.Created),
		})
	}

	for _, l := range rep.StaleLocks {
		res.StaleLocks = append(res.StaleLocks, &localv1.StaleLock{
			FolderId: l.FolderID, Project: l.Project, Path: l.Path,
			Modified: timestamppb.New(l.Modified),
		})
	}

	return &res, nil
}

func projectStatusProto(p status.ProjectStatus, names map[string]string) *localv1.ProjectStatus {
	out := localv1.ProjectStatus{
		Name:          p.Name,
		Watches:       int32(p.Watches),       //nolint:gosec // a count of watches
		OpenConflicts: int32(p.OpenConflicts), //nolint:gosec // a count of conflicts
	}

	switch p.State {
	case status.Active:
		out.State = localv1.ProjectState_PROJECT_STATE_ACTIVE
	case status.Inactive:
		out.State = localv1.ProjectState_PROJECT_STATE_INACTIVE
	case status.Dormant:
		out.State = localv1.ProjectState_PROJECT_STATE_DORMANT
	case status.OptedOut:
		out.State = localv1.ProjectState_PROJECT_STATE_OPTED_OUT
	case status.Unknown:
		out.State = localv1.ProjectState_PROJECT_STATE_UNKNOWN
	}

	out.Since = optTime(p.Since)
	out.LastActivity = optTime(p.LastActivity)
	out.NextScan = optTime(p.NextScan)
	out.Scanned = optTime(p.Scanned)

	for _, d := range p.Demoted {
		out.Demoted = append(out.Demoted, &localv1.DemotedDirectory{
			Path:      d.Path,
			Reason:    string(d.Reason),
			Rule:      d.Rule,
			DataFiles: int32(d.DataFiles), //nolint:gosec // a count of files
		})
	}

	for _, pp := range p.Peers {
		out.Peers = append(out.Peers, &localv1.ProjectPeer{
			Id: pp.ID, Name: names[pp.ID], Connected: pp.Connected,
			Shares: pp.Shares, InSync: pp.InSync, State: projectPeerState(pp),
		})
	}

	return &out
}

func projectPeerState(pp status.ProjectPeer) localv1.ProjectPeerState {
	switch {
	case !pp.Connected:
		return localv1.ProjectPeerState_PROJECT_PEER_STATE_OFFLINE
	case !pp.Shares:
		return localv1.ProjectPeerState_PROJECT_PEER_STATE_NOT_SHARING
	case pp.FirstScan:
		return localv1.ProjectPeerState_PROJECT_PEER_STATE_FIRST_SCAN
	case pp.InSync:
		return localv1.ProjectPeerState_PROJECT_PEER_STATE_IN_SYNC
	default:
		return localv1.ProjectPeerState_PROJECT_PEER_STATE_SYNCING
	}
}

func optTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}

	return timestamppb.New(t)
}

// ListHistory implements localv1connect.StatusServiceHandler.
func (s *StatusService) ListHistory(
	ctx context.Context, req *localv1.ListHistoryRequest,
) (*localv1.ListHistoryResponse, error) {
	if req.GetFolderId() == "" || req.GetProject() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			errors.New("folder_id and project are required"))
	}

	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = history.DefaultLimit
	}

	limit = min(limit, history.MaxLimit)

	// One more than a page tells whether there is another.
	entries, err := s.history.List(ctx, history.Query{
		FolderID: req.GetFolderId(),
		Project:  req.GetProject(),
		Path:     strings.Trim(req.GetPath(), "/"),
		Prefix:   req.GetPrefix(),
		Before:   req.GetPageToken(),
		Limit:    limit + 1,
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	var res localv1.ListHistoryResponse

	if len(entries) > limit {
		entries = entries[:limit]
		res.NextPageToken = entries[limit-1].ID
	}

	names, err := s.peerNames(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	for _, e := range entries {
		res.Entries = append(res.Entries, &localv1.HistoryEntry{
			Id:               e.ID,
			Path:             e.Path,
			Kind:             string(e.Kind),
			Op:               opProto(e.Op),
			Size:             e.Size,
			ChangedBy:        e.ChangedBy,
			ChangedByName:    names[e.ChangedBy],
			ReceivedFrom:     e.ReceivedFrom,
			ReceivedFromName: names[e.ReceivedFrom],
			At:               timestamppb.New(e.At),
		})
	}

	return &res, nil
}

func (s *StatusService) peerNames(ctx context.Context) (map[string]string, error) {
	peers, err := s.peers.Store().List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list peers: %w", err)
	}

	names := map[string]string{s.peers.ID(): s.peers.Name()}

	for _, p := range peers {
		names[p.ID] = p.Name
	}

	return names, nil
}

func opProto(op history.Op) localv1.ChangeOp {
	switch op {
	case history.Create:
		return localv1.ChangeOp_CHANGE_OP_CREATE
	case history.Modify:
		return localv1.ChangeOp_CHANGE_OP_MODIFY
	case history.Delete:
		return localv1.ChangeOp_CHANGE_OP_DELETE
	}

	return localv1.ChangeOp_CHANGE_OP_UNSPECIFIED
}

// GetSyncSummary implements localv1connect.StatusServiceHandler.
func (s *StatusService) GetSyncSummary(
	ctx context.Context, _ *localv1.GetSyncSummaryRequest,
) (*localv1.GetSyncSummaryResponse, error) {
	rep, err := s.status.CollectQuick(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	pending, err := s.rules.PendingLargeFiles(ctx, "", "")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	return summarize(rep, len(pending), s.peers.Protocols()), nil
}

// SetChanges gives the service what tells it the sync summary may have
// changed. Without it, WatchSyncSummary works the summary out every
// watchFallback.
func (s *StatusService) SetChanges(src ChangeSource) {
	s.changes = src
}

// StopWatches ends every WatchSyncSummary stream, and any started later
// at once, so that the server they run on can shut down.
func (s *StatusService) StopWatches() {
	s.stopOnce.Do(func() { close(s.stopping) })
}

// WatchSyncSummary implements localv1connect.StatusServiceHandler.
func (s *StatusService) WatchSyncSummary(
	ctx context.Context, _ *localv1.WatchSyncSummaryRequest,
	stream *connect.ServerStream[localv1.WatchSyncSummaryResponse],
) error {
	var (
		last *localv1.GetSyncSummaryResponse
		at   time.Time
	)

	for {
		// Taken before the summary is worked out, so that a change
		// while it is is not missed.
		changed := []<-chan struct{}{s.stopping}
		if s.changes != nil {
			changed = append(changed, s.changes()...)
		}

		select {
		case <-s.stopping:
			return nil
		default:
		}

		if wait := watchMinInterval - time.Since(at); !at.IsZero() && wait > 0 {
			err := sleep(ctx, wait)
			if err != nil {
				return connect.NewError(connect.CodeCanceled, err)
			}
		}

		at = time.Now()

		sum, err := s.GetSyncSummary(ctx, &localv1.GetSyncSummaryRequest{})
		if err != nil {
			if ctx.Err() != nil {
				return connect.NewError(connect.CodeCanceled, ctx.Err())
			}

			return err
		}

		if last == nil || !proto.Equal(sum, last) {
			err := stream.Send(&localv1.WatchSyncSummaryResponse{Summary: sum})
			if err != nil {
				return err //nolint:wrapcheck // the stream's own error
			}

			last = sum
		}

		err = waitAny(ctx, watchFallback, changed)
		if err != nil {
			return connect.NewError(connect.CodeCanceled, err)
		}

		// Let the rest of a burst of changes arrive.
		err = sleep(ctx, watchSettle)
		if err != nil {
			return connect.NewError(connect.CodeCanceled, err)
		}
	}
}

// waitAny waits until one of chans is closed, max has passed, or ctx
// ends; only the last is an error.
func waitAny(ctx context.Context, maxWait time.Duration, chans []<-chan struct{}) error {
	timer := time.NewTimer(maxWait)
	defer timer.Stop()

	cases := make([]reflect.SelectCase, 0, len(chans)+2)
	cases = append(cases,
		reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())},
		reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(timer.C)})

	for _, c := range chans {
		cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(c)})
	}

	chosen, _, _ := reflect.Select(cases)
	if chosen == 0 {
		return ctx.Err()
	}

	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func summarize(rep *status.Report, pendingLarge int, ours peering.ProtocolRange) *localv1.GetSyncSummaryResponse {
	var res localv1.GetSyncSummaryResponse

	count := func(n int) int32 { return int32(min(n, math.MaxInt32)) } //nolint:gosec // clamped

	res.Conflicts = count(len(rep.Conflicts))
	res.PendingLargeFiles = count(pendingLarge)

	var pendingPeers, paired, connected, upgrade, syncing, unprepared, demoted, firstScan int

	for _, p := range rep.Peers {
		switch p.Peer.State() {
		case peering.StatePending:
			pendingPeers++
		case peering.StatePaired:
			paired++

			if p.Connected {
				connected++
			}
		case peering.StateRequested:
		}

		if p.Peer.NeedsUpgrade(ours) {
			upgrade++
		}
	}

	for _, f := range rep.Folders {
		if !f.Prepared {
			unprepared++
		}

		if f.FirstScan {
			firstScan++
		}

		for _, p := range f.Projects {
			demoted += len(p.Demoted)

			for _, pp := range p.Peers {
				if pp.Connected && pp.Shares && !pp.InSync {
					syncing++

					break
				}
			}
		}
	}

	res.PendingPeers = count(pendingPeers)
	res.PairedPeers = count(paired)
	res.ConnectedPeers = count(connected)
	res.PeersNeedingUpgrade = count(upgrade)
	res.SyncingProjects = count(syncing)
	res.UnpreparedFolders = count(unprepared)
	res.DemotedDirectories = count(demoted)
	res.FirstScanFolders = count(firstScan)

	switch {
	case res.Conflicts > 0:
		res.State = localv1.SyncState_SYNC_STATE_CONFLICTS
	case res.SyncingProjects > 0, res.FirstScanFolders > 0:
		res.State = localv1.SyncState_SYNC_STATE_SYNCING
	default:
		res.State = localv1.SyncState_SYNC_STATE_SYNCED
	}

	return &res
}
