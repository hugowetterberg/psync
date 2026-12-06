package localapi

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
	"github.com/hugowetterberg/psync/internal/gen/psync/local/v1/localv1connect"
	"github.com/hugowetterberg/psync/internal/identity"
	"github.com/hugowetterberg/psync/internal/peering"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// PeerService implements localv1connect.PeerServiceHandler on top of the
// daemon's peering service.
//
// AddPeer and AcceptPeer approve a peer. The design asks for an interactive
// confirmation first (a TTY prompt in the CLI, a click in the app), which
// the caller obtains: the socket cannot tell a person from a process
// running as them, so this is a speed bump, not a wall.
type PeerService struct {
	peers *peering.Service
}

var _ localv1connect.PeerServiceHandler = (*PeerService)(nil)

// NewPeerService creates the service.
func NewPeerService(peers *peering.Service) *PeerService {
	return &PeerService{peers: peers}
}

// ProbePeer implements localv1connect.PeerServiceHandler.
func (s *PeerService) ProbePeer(
	ctx context.Context, req *localv1.ProbePeerRequest,
) (*localv1.ProbePeerResponse, error) {
	id, addr, err := s.peers.Probe(ctx, req.GetAddresses())
	if err != nil {
		return nil, peerError(err)
	}

	return &localv1.ProbePeerResponse{Id: id, Address: addr}, nil
}

// AddPeer implements localv1connect.PeerServiceHandler.
func (s *PeerService) AddPeer(
	ctx context.Context, req *localv1.AddPeerRequest,
) (*localv1.AddPeerResponse, error) {
	p, err := s.peers.Add(ctx, req.GetAddresses(), req.GetId())
	if err != nil {
		return nil, peerError(err)
	}

	return &localv1.AddPeerResponse{Peer: s.peerProto(p)}, nil
}

// AcceptPeer implements localv1connect.PeerServiceHandler.
func (s *PeerService) AcceptPeer(
	ctx context.Context, req *localv1.AcceptPeerRequest,
) (*localv1.AcceptPeerResponse, error) {
	p, err := s.peers.Accept(ctx, req.GetId())
	if err != nil {
		return nil, peerError(err)
	}

	return &localv1.AcceptPeerResponse{Peer: s.peerProto(p)}, nil
}

// ForgetPeer implements localv1connect.PeerServiceHandler.
func (s *PeerService) ForgetPeer(
	ctx context.Context, req *localv1.ForgetPeerRequest,
) (*localv1.ForgetPeerResponse, error) {
	err := s.peers.Forget(ctx, req.GetId())
	if err != nil {
		return nil, peerError(err)
	}

	return &localv1.ForgetPeerResponse{}, nil
}

// ListPeers implements localv1connect.PeerServiceHandler.
func (s *PeerService) ListPeers(
	ctx context.Context, _ *localv1.ListPeersRequest,
) (*localv1.ListPeersResponse, error) {
	peers, err := s.peers.Store().List(ctx)
	if err != nil {
		return nil, peerError(err)
	}

	res := localv1.ListPeersResponse{
		Id:          s.peers.ID(),
		ProtocolMin: s.peers.Protocols().Min,
		ProtocolMax: s.peers.Protocols().Max,
	}

	for _, p := range peers {
		res.Peers = append(res.Peers, s.peerProto(p))
	}

	return &res, nil
}

func (s *PeerService) peerProto(p peering.Peer) *localv1.Peer {
	out := localv1.Peer{
		Id:              p.ID,
		Name:            p.Name,
		LastAddress:     p.LastAddress,
		ProtocolMin:     p.Protocols.Min,
		ProtocolMax:     p.Protocols.Max,
		ProtocolVersion: p.ProtocolVersion,
		NeedsUpgrade:    p.NeedsUpgrade(s.peers.Protocols()),
		LastError:       p.LastError,
		RequestedAt:     timestamppb.New(p.RequestedAt),
	}

	switch p.State() {
	case peering.StatePending:
		out.State = localv1.PeerState_PEER_STATE_PENDING
	case peering.StateRequested:
		out.State = localv1.PeerState_PEER_STATE_REQUESTED
	case peering.StatePaired:
		out.State = localv1.PeerState_PEER_STATE_PAIRED
	}

	if !p.LastSeen.IsZero() {
		out.LastSeen = timestamppb.New(p.LastSeen)
	}

	for _, a := range p.Addresses {
		out.Addresses = append(out.Addresses, a.Addr)
	}

	return &out
}

func peerError(err error) error {
	code := connect.CodeInternal

	switch {
	case errors.Is(err, identity.ErrInvalidID),
		errors.Is(err, peering.ErrSelf),
		errors.Is(err, peering.ErrNoAddresses),
		errors.Is(err, peering.ErrInvalidAddress):
		code = connect.CodeInvalidArgument
	case errors.Is(err, peering.ErrUnknownPeer):
		code = connect.CodeNotFound
	case errors.Is(err, peering.ErrNotPending):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, peering.ErrUnreachable):
		code = connect.CodeUnavailable
	}

	return connect.NewError(code, err)
}
